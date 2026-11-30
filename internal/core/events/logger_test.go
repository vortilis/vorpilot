// logger_test.go holds the quiet logger the package's tests share. It carries
// no build tag: credential_reacquire_test.go builds under every tag, so a
// helper kept in a `!integration` file broke `go vet -tags integration`.
package events

import logpkg "vortilis.com/vorpilot/pkg/logger"

// testLogger is an error-level JSON logger, quiet in test output.
func testLogger() *logpkg.Logger {
	logger, err := logpkg.New(&logpkg.Config{
		Level:  logpkg.LevelError,
		Format: "json",
		Output: "stdout",
	})
	if err != nil {
		panic(err)
	}
	return logger
}
