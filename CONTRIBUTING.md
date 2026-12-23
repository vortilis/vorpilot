# Contributing

Thank you for your interest in VorPilot.

## Issues are welcome

Found a bug or missing something? [Open an issue](https://github.com/vortilis/vorpilot/issues/new/choose)
with the bug or feature template. Security problems go through
[SECURITY.md](SECURITY.md), never a public issue.

## Pull requests are not accepted

VorPilot is developed by a small team outside this repository, and the code
published here is a copy of that work. We cannot take changes from pull
requests, so only the team can open them here. If you have a fix in mind,
describe it in an issue: a clear report with the change you would make is the
fastest way to get it in.

## Building and testing

You need Git, `make`, Node.js 22 and a Go of any recent version: the build
installs the exact Go and Wails CLI it pins (`scripts/go-toolchain`) with the Go
it finds first. For the Desktop app, also the Xcode Command Line Tools on
macOS, a C toolchain with GTK 3 and WebKitGTK 4.1 on Linux, and Git Bash (or
MSYS2) on Windows, where the build has not been tested. Docker is needed only
for the Server CE images and the demo, Helm only for the chart checks.
[QUICKSTART.md](QUICKSTART.md) lists the packages per platform.

```bash
make desktop          # the Desktop app for this machine → desktop/build/bin/
make scout            # the Scout server binary → bin/scout
make images           # the Server CE images, built by Docker
make test             # Go tests
make test-frontend    # type-check, lint and unit tests of the web UI
make chart-check      # lint and render the Server CE chart
```

The comment at the top of the [Makefile](Makefile) lists every target and the
variables a build may set.
