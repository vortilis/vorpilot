// file_transfers_test.go — Unit tests for the table of file transfers in
// flight (start, cancel, end, a cancel that overtakes its start) and the
// cancel bindings built on it, UploadFileFromPath's included.

package backend

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/grpc"
	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

func TestTransferTable_CancelEndsTheTransfersContext(t *testing.T) {
	table := newTransferTable()
	ctx, end, ok := table.start(context.Background(), uploadKey("op-1"))
	if !ok {
		t.Fatal("start refused a new key")
	}
	defer end()

	table.cancel(uploadKey("op-1"))
	if !errors.Is(ctx.Err(), context.Canceled) {
		t.Fatalf("ctx.Err() = %v after cancel, want context.Canceled", ctx.Err())
	}
}

func TestTransferTable_EndForgetsTheKey(t *testing.T) {
	table := newTransferTable()
	ctx, end, _ := table.start(context.Background(), downloadKey("s-1"))
	end()
	if ctx.Err() == nil {
		t.Fatal("end left the transfer's context running")
	}
	if n := len(table.cancels); n != 0 {
		t.Fatalf("%d transfers recorded after end, want 0", n)
	}
	// The key is free again.
	if _, end2, ok := table.start(context.Background(), downloadKey("s-1")); !ok {
		t.Fatal("start refused a key whose transfer had ended")
	} else {
		end2()
	}
}

// Wails runs each binding call on its own goroutine: CancelUpload may arrive
// before the UploadFileFromPath it cancels has started. That upload starts
// cancelled instead of running to its end.
func TestTransferTable_CancelBeforeStartIsHonoured(t *testing.T) {
	table := newTransferTable()
	table.cancel(uploadKey("op-1"))

	ctx, end, ok := table.start(context.Background(), uploadKey("op-1"))
	defer end()
	if !ok {
		t.Fatal("start refused a key cancelled before it started")
	}
	if !errors.Is(ctx.Err(), context.Canceled) {
		t.Fatalf("ctx.Err() = %v, want context.Canceled", ctx.Err())
	}
	if _, kept := table.early[uploadKey("op-1")]; kept {
		t.Fatal("the early cancel was kept after its start took it")
	}
	// It takes only its own key.
	other, endOther, _ := table.start(context.Background(), uploadKey("op-2"))
	defer endOther()
	if other.Err() != nil {
		t.Fatal("an early cancel of one key cancelled another")
	}
}

// A cancel whose transfer never came is dropped once it is older than
// earlyCancelTTL: the table does not grow with cancels of finished transfers.
func TestTransferTable_EarlyCancelExpires(t *testing.T) {
	table := newTransferTable()
	table.cancel(uploadKey("stale"))
	table.early[uploadKey("stale")] = time.Now().Add(-earlyCancelTTL - time.Second)

	ctx, end, _ := table.start(context.Background(), uploadKey("stale"))
	defer end()
	if ctx.Err() != nil {
		t.Fatal("an expired early cancel cancelled a new transfer")
	}
	if n := len(table.early); n != 0 {
		t.Fatalf("%d early cancels kept, want the expired one dropped", n)
	}
}

// A second transfer under a key in flight is refused: it could not be
// cancelled apart from the first, and the first must stay cancellable.
func TestTransferTable_KeyInFlightIsRefused(t *testing.T) {
	table := newTransferTable()
	first, end, _ := table.start(context.Background(), uploadKey("op-1"))
	defer end()

	second, endSecond, ok := table.start(context.Background(), uploadKey("op-1"))
	endSecond()
	if ok {
		t.Fatal("start accepted a key already in flight")
	}
	if second.Err() == nil {
		t.Fatal("the refused transfer's context is running")
	}
	if first.Err() != nil {
		t.Fatal("the refusal ended the transfer in flight")
	}
	table.cancel(uploadKey("op-1"))
	if first.Err() == nil {
		t.Fatal("the transfer in flight is no longer cancellable")
	}
}

// Downloads and uploads have separate key spaces: an upload ID the frontend
// makes never cancels a download whose session ID happens to be equal.
func TestTransferTable_DownloadAndUploadKeysDoNotCollide(t *testing.T) {
	table := newTransferTable()
	download, endDownload, _ := table.start(context.Background(), downloadKey("same"))
	defer endDownload()
	_, endUpload, ok := table.start(context.Background(), uploadKey("same"))
	defer endUpload()
	if !ok {
		t.Fatal("an upload was refused for a download's ID")
	}
	table.cancel(uploadKey("same"))
	if download.Err() != nil {
		t.Fatal("cancelling the upload cancelled the download")
	}
}

// blockingActionClient is Scout's ActionService whose UploadFileChunk runs
// until its call is cancelled — a tar into a pod that hangs.
type blockingActionClient struct {
	scoutv1.ActionServiceClient
	started chan struct{}
}

func (c *blockingActionClient) UploadFileChunk(ctx context.Context, _ *scoutv1.UploadChunkRequest, _ ...grpc.CallOption) (*scoutv1.UploadChunkResponse, error) {
	close(c.started)
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestUploadFileFromPath_CancelUploadEndsTheCall(t *testing.T) {
	local := filepath.Join(t.TempDir(), "a.bin")
	if err := os.WriteFile(local, []byte("payload"), 0o600); err != nil {
		t.Fatal(err)
	}
	client := &blockingActionClient{started: make(chan struct{})}
	b := &ScoutBackend{serverCtx: context.Background(), transfers: newTransferTable(), actionClient: client}
	req := UploadFromPathRequest{
		LocalPath: local, ClusterID: "c", Namespace: "n", PodName: "p",
		DestinationPath: "/tmp/a.bin", OperationID: "op-1",
	}

	done := make(chan UploadFromPathResponse, 1)
	go func() { done <- b.UploadFileFromPath(req) }()
	<-client.started

	// A second call under the ID in flight is refused, the first keeps going.
	if dup := b.UploadFileFromPath(req); dup.Success || dup.Error == "" {
		t.Fatalf("a second upload under the same operation ID = %+v, want refused", dup)
	}

	b.CancelUpload("op-1")
	select {
	case resp := <-done:
		if resp.Success || resp.Error != "upload cancelled" {
			t.Fatalf("cancelled upload = %+v, want the error %q", resp, "upload cancelled")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("CancelUpload did not end the call")
	}
	if n := len(b.transfers.cancels); n != 0 {
		t.Fatalf("%d transfers recorded after the call ended, want 0", n)
	}
}

func TestCancelBindings_ReachTheirTransfers(t *testing.T) {
	b := &ScoutBackend{transfers: newTransferTable()}
	download, endDownload, _ := b.transfers.start(context.Background(), downloadKey("s-1"))
	defer endDownload()
	upload, endUpload, _ := b.transfers.start(context.Background(), uploadKey("op-1"))
	defer endUpload()

	b.CancelUpload("op-1")
	if upload.Err() == nil || download.Err() != nil {
		t.Fatalf("after CancelUpload: upload %v, download %v; want only the upload cancelled", upload.Err(), download.Err())
	}
	b.CancelDownload("s-1")
	if download.Err() == nil {
		t.Fatal("CancelDownload left the download running")
	}
	b.CancelUpload("unknown") // no-op
}
