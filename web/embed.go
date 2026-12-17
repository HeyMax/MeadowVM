// Package web packages the standalone console into the meadowvm executable.
package web

import "embed"

//go:embed *.html *.css *.js *.svg
var Assets embed.FS
