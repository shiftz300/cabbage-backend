package web

import "embed"

//go:embed index.html demo.css demo.js
var Assets embed.FS
