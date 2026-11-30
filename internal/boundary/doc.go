// Package boundary holds no code: its tests pin source-level rules of the whole
// tree. That the open core stays free of the closed extension — no closed
// directory is re-created, no core file imports the extension overlay, and no
// core file carries an extension-only process, file, identifier or setting
// (`make boundary` pins the same at the package-graph level under every tag
// and OS). What the tree holds and the language of its sources. And the one
// code rule a compiler cannot see: no writes to objects shared by informer caches.
package boundary
