// main.go is the free core's Scout binary: scoutmain.Main without an extension.
// A binary with an extension is the same three lines with it; the
// process roles live in internal/app/scoutmain.
package main

import "vortilis.com/vorpilot/internal/app/scoutmain"

func main() {
	scoutmain.Main(nil)
}
