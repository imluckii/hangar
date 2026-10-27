// Package web embeds the built admin panel (dist/) so the hangar binary
// ships as a single file. dist is produced by `make build-web`
// (npm ci + npm run build); the committed .placeholder keeps this package
// compilable before the first web build.
package web

import "embed"

// Dist holds the Vite build output: index.html plus hashed assets/.
//
//go:embed all:dist
var Dist embed.FS
