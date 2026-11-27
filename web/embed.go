// Package web menanamkan frontend statis ke dalam binary.
package web

import "embed"

//go:embed index.html app.js style.css logo.png
var FS embed.FS
