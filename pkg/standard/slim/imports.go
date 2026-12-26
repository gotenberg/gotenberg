package slim

import (
	// Gotenberg modules (slim variant — no Chromium nor LibreOffice).
	_ "github.com/gotenberg/gotenberg/v9/pkg/modules/api"
	_ "github.com/gotenberg/gotenberg/v9/pkg/modules/convert"
	_ "github.com/gotenberg/gotenberg/v9/pkg/modules/pdf"
	_ "github.com/gotenberg/gotenberg/v9/pkg/modules/webhook"
)
