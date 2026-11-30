package kubernetes

import (
	"fmt"
	"sync"
	"testing"
	"time"

	logpkg "vortilis.com/vorpilot/pkg/logger"
)

func TestNewDiscoveryNotifier(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "ERROR",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	notifier := NewDiscoveryNotifier("test-cluster", 2*time.Second, logger)

	if notifier == nil {
		t.Fatal("Expected notifier to be non-nil")
	}
	if notifier.clusterID != "test-cluster" {
		t.Errorf("Expected clusterID 'test-cluster', got: %s", notifier.clusterID)
	}
	if notifier.debounceInterval != 2*time.Second {
		t.Errorf("Expected debounceInterval 2s, got: %v", notifier.debounceInterval)
	}
	if notifier.subscribers == nil {
		t.Error("Expected subscribers map to be initialized")
	}
	if notifier.stopped {
		t.Error("Expected notifier not to be stopped initially")
	}
}

func TestDiscoveryNotifier_Subscribe(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "ERROR",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	notifier := NewDiscoveryNotifier("test-cluster", 100*time.Millisecond, logger)

	// Subscribe the first subscriber
	ch1 := notifier.Subscribe("subscriber-1")
	if ch1 == nil {
		t.Fatal("Expected channel to be non-nil")
	}

	if notifier.SubscriberCount() != 1 {
		t.Errorf("Expected 1 subscriber, got: %d", notifier.SubscriberCount())
	}

	// Subscribe the second subscriber
	ch2 := notifier.Subscribe("subscriber-2")
	if ch2 == nil {
		t.Fatal("Expected channel to be non-nil")
	}

	if notifier.SubscriberCount() != 2 {
		t.Errorf("Expected 2 subscribers, got: %d", notifier.SubscriberCount())
	}

	// Different subscriber IDs get different channels
	ch3 := notifier.Subscribe("subscriber-3")
	if ch1 == ch3 {
		t.Error("Expected different channels for different subscriber IDs")
	}

	if notifier.SubscriberCount() != 3 {
		t.Errorf("Expected 3 subscribers, got: %d", notifier.SubscriberCount())
	}
}

func TestDiscoveryNotifier_Unsubscribe(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "ERROR",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	notifier := NewDiscoveryNotifier("test-cluster", 100*time.Millisecond, logger)

	ch := notifier.Subscribe("subscriber-1")
	if notifier.SubscriberCount() != 1 {
		t.Errorf("Expected 1 subscriber, got: %d", notifier.SubscriberCount())
	}

	// Unsubscribe
	notifier.Unsubscribe("subscriber-1")

	if notifier.SubscriberCount() != 0 {
		t.Errorf("Expected 0 subscribers after unsubscribe, got: %d", notifier.SubscriberCount())
	}

	// The channel should be closed
	select {
	case _, ok := <-ch:
		if ok {
			t.Error("Expected channel to be closed after unsubscribe")
		}
	case <-time.After(100 * time.Millisecond):
		t.Error("Timeout waiting for channel close")
	}

	// Unsubscribe of a non-existent subscriber must not panic
	notifier.Unsubscribe("non-existent")
	if notifier.SubscriberCount() != 0 {
		t.Errorf("Expected 0 subscribers, got: %d", notifier.SubscriberCount())
	}
}

func TestDiscoveryNotifier_Debouncing(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "ERROR",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	// Short debounce interval for the test
	debounceInterval := 100 * time.Millisecond
	notifier := NewDiscoveryNotifier("test-cluster", debounceInterval, logger)

	ch := notifier.Subscribe("subscriber-1")

	// Trigger several notifications within the debounce window
	for i := 0; i < 5; i++ {
		notifier.NotifyDebounced()
		time.Sleep(20 * time.Millisecond) // Less than the debounce interval
	}

	// Wait for the debounce window to end
	time.Sleep(debounceInterval + 50*time.Millisecond)

	// There should be only ONE notification (debounced)
	notificationCount := 0
	timeout := time.After(200 * time.Millisecond)

	for {
		select {
		case _, ok := <-ch:
			if !ok {
				t.Fatal("Channel closed unexpectedly")
			}
			notificationCount++
		case <-timeout:
			// Timeout - check the result
			if notificationCount != 1 {
				t.Errorf("Expected 1 debounced notification, got: %d", notificationCount)
			}
			return
		}
	}
}

func TestDiscoveryNotifier_MultipleSubscribers(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "ERROR",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	debounceInterval := 50 * time.Millisecond
	notifier := NewDiscoveryNotifier("test-cluster", debounceInterval, logger)

	// Subscribe 3 subscribers
	ch1 := notifier.Subscribe("subscriber-1")
	ch2 := notifier.Subscribe("subscriber-2")
	ch3 := notifier.Subscribe("subscriber-3")

	// Trigger notification
	notifier.NotifyDebounced()

	// Wait for the debounce window
	time.Sleep(debounceInterval + 50*time.Millisecond)

	// All subscribers should get the notification
	receivedCount := 0
	timeout := time.After(200 * time.Millisecond)

	for {
		select {
		case _, ok := <-ch1:
			if ok {
				receivedCount++
			}
		case _, ok := <-ch2:
			if ok {
				receivedCount++
			}
		case _, ok := <-ch3:
			if ok {
				receivedCount++
			}
		case <-timeout:
			if receivedCount != 3 {
				t.Errorf("Expected 3 subscribers to receive notification, got: %d", receivedCount)
			}
			return
		}
	}
}

func TestDiscoveryNotifier_Stop(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "ERROR",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	notifier := NewDiscoveryNotifier("test-cluster", 100*time.Millisecond, logger)

	ch1 := notifier.Subscribe("subscriber-1")
	ch2 := notifier.Subscribe("subscriber-2")

	if notifier.SubscriberCount() != 2 {
		t.Errorf("Expected 2 subscribers, got: %d", notifier.SubscriberCount())
	}

	// Stop notifier
	notifier.Stop()

	// Check that stopped=true
	if !notifier.stopped {
		t.Error("Expected notifier to be stopped")
	}

	// All channels should be closed
	select {
	case _, ok := <-ch1:
		if ok {
			t.Error("Expected ch1 to be closed after Stop")
		}
	case <-time.After(100 * time.Millisecond):
		t.Error("Timeout waiting for ch1 close")
	}

	select {
	case _, ok := <-ch2:
		if ok {
			t.Error("Expected ch2 to be closed after Stop")
		}
	case <-time.After(100 * time.Millisecond):
		t.Error("Timeout waiting for ch2 close")
	}

	// The subscriber count should be 0
	if notifier.SubscriberCount() != 0 {
		t.Errorf("Expected 0 subscribers after Stop, got: %d", notifier.SubscriberCount())
	}

	// A repeated Stop must not panic
	notifier.Stop()

	// NotifyDebounced after Stop must not panic
	notifier.NotifyDebounced()
}

func TestDiscoveryNotifier_ThreadSafety(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "ERROR",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	notifier := NewDiscoveryNotifier("test-cluster", 50*time.Millisecond, logger)

	var wg sync.WaitGroup

	// Concurrent subscribes
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			ch := notifier.Subscribe(fmt.Sprintf("subscriber-%d", id))
			defer notifier.Unsubscribe(fmt.Sprintf("subscriber-%d", id))

			// Wait for notifications
			timeout := time.After(300 * time.Millisecond)
			for {
				select {
				case <-ch:
					// Got notification
				case <-timeout:
					return
				}
			}
		}(i)
	}

	// Concurrent notifications
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			time.Sleep(time.Duration(i) * 10 * time.Millisecond)
			notifier.NotifyDebounced()
		}()
	}

	// Wait for all goroutines to finish
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		// Success
	case <-time.After(2 * time.Second):
		t.Fatal("Timeout waiting for concurrent operations")
	}

	// Check that the notifier is in a consistent state
	if notifier.SubscriberCount() != 0 {
		t.Errorf("Expected 0 subscribers after cleanup, got: %d", notifier.SubscriberCount())
	}
}

func TestDiscoveryNotifier_BackpressureHandling(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "ERROR",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	debounceInterval := 50 * time.Millisecond
	notifier := NewDiscoveryNotifier("test-cluster", debounceInterval, logger)

	// Subscribe but do NOT read from the channel (emulates a slow subscriber)
	_ = notifier.Subscribe("slow-subscriber")

	// Trigger notifications
	for i := 0; i < 5; i++ {
		notifier.NotifyDebounced()
		time.Sleep(debounceInterval + 20*time.Millisecond)
	}

	// The notifier must not block on a slow subscriber
	// (sendNotifications uses select/default)

	// Check that the subscriber is still subscribed
	if notifier.SubscriberCount() != 1 {
		t.Errorf("Expected 1 subscriber, got: %d", notifier.SubscriberCount())
	}
}

func TestDiscoveryNotifier_SendNotifications_PanicRecovery(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "ERROR",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	notifier := NewDiscoveryNotifier("test-cluster", 100*time.Millisecond, logger)

	// Subscribe two subscribers
	ch1 := notifier.Subscribe("subscriber-1")
	ch2 := notifier.Subscribe("subscriber-2")

	if ch1 == nil || ch2 == nil {
		t.Fatal("Expected channels to be non-nil")
	}

	// Close the subscriber-1 channel directly (simulates a race condition)
	close(ch1)

	// Call sendNotifications synchronously — it must recover without a panic
	notifier.SendNotificationsForTest()

	// subscriber-2 should get the notification
	select {
	case _, ok := <-ch2:
		if !ok {
			t.Error("Expected notification on ch2, but channel was closed")
		}
	case <-time.After(1 * time.Second):
		t.Error("Timeout waiting for notification on subscriber-2")
	}

	// The notifier should keep working after the recovery
	notifier.SendNotificationsForTest()

	select {
	case _, ok := <-ch2:
		if !ok {
			t.Error("Expected second notification on ch2, but channel was closed")
		}
	case <-time.After(1 * time.Second):
		t.Error("Timeout waiting for second notification on subscriber-2")
	}
}

func TestDiscoveryNotifier_ConcurrentUnsubscribeDuringSend(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "ERROR",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	for iteration := 0; iteration < 100; iteration++ {
		notifier := NewDiscoveryNotifier("test-cluster", 100*time.Millisecond, logger)

		// Subscribe 10 subscribers
		for i := 0; i < 10; i++ {
			notifier.Subscribe(fmt.Sprintf("subscriber-%d", i))
		}

		var wg sync.WaitGroup

		// Parallel: send notifications
		wg.Add(1)
		go func() {
			defer wg.Done()
			notifier.SendNotificationsForTest()
		}()

		// Parallel: unsubscribe random subscribers
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 5; i++ {
				notifier.Unsubscribe(fmt.Sprintf("subscriber-%d", i))
			}
		}()

		wg.Wait()
		notifier.Stop()
	}
}

func TestDiscoveryNotifier_SubscribeOnStopped(t *testing.T) {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  "WARN",
		Format: "text",
		Output: "stdout",
	})
	if err != nil {
		t.Fatalf("Failed to create logger: %v", err)
	}

	notifier := NewDiscoveryNotifier("test-cluster", 100*time.Millisecond, logger)

	// Stop notifier
	notifier.Stop()

	// Subscribe on a stopped notifier should return nil
	ch := notifier.Subscribe("subscriber-1")
	if ch != nil {
		t.Error("Expected nil channel from Subscribe on stopped notifier")
	}

	// The subscriber count should be 0
	if notifier.SubscriberCount() != 0 {
		t.Errorf("Expected 0 subscribers, got: %d", notifier.SubscriberCount())
	}
}
