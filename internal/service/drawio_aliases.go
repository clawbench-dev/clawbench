package service

import "clawbench/internal/drawio"

// The draw.io editor install lives in internal/drawio: it downloads, verifies
// and unpacks a third-party archive and owns no session state at all, so it has
// no business sitting in the session runtime package. These aliases keep the
// service.Xxx names the handler and main already use.

type DrawioStatus = drawio.DrawioStatus

var (
	ErrDrawioInstallBusy    = drawio.ErrDrawioInstallBusy
	DrawioVersion           = drawio.DrawioVersion
	DrawioInstallDir        = drawio.DrawioInstallDir
	DrawioBasePath          = drawio.DrawioBasePath
	DrawioReady             = drawio.DrawioReady
	GetDrawioStatus         = drawio.GetDrawioStatus
	StartDrawioInstall      = drawio.StartDrawioInstall
	InstallDrawioFromReader = drawio.InstallDrawioFromReader
)
