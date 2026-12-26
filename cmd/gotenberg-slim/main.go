package main

import (
	gotenbergcmd "github.com/gotenberg/gotenberg/v9/cmd"
	// Gotenberg modules (slim variant — no Chromium nor LibreOffice).
	_ "github.com/gotenberg/gotenberg/v9/pkg/standard/slim"
)

func main() {
	gotenbergcmd.Run()
}
