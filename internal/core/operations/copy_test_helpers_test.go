// copy_test_helpers_test.go contains helpers used only by file-copy unit tests.
package operations

func (fch *FileCopyHandler) getBufferMultiplier() int {
	if fch.downloadConfig != nil && fch.downloadConfig.BufferMultiplier > 0 {
		return fch.downloadConfig.BufferMultiplier
	}
	return 256
}
