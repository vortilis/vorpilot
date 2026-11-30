// Package frontend embeds the built web UI (frontend/dist) for the Desktop shell.
//
// It lives here and not in desktop/ because //go:embed cannot reach outside
// the directory of the package that declares it. The directory must contain a
// build (`npm run build`) before Go code that imports this package compiles;
// `make` targets create it first, and `wails build` runs the frontend build
// itself.
package frontend

import "embed"

// Dist is the built UI. Paths keep the dist/ prefix; the Wails asset server
// finds index.html below the root on its own.
//
//go:embed all:dist
var Dist embed.FS
