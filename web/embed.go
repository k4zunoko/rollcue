// Package web embeds static assets for the rollcue mobile Web GUI.
package web

import "embed"

// StaticFS holds the embedded static files served by rollcue serve.
//
//go:embed static/*
var StaticFS embed.FS
