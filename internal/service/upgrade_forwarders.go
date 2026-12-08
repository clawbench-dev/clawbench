package service

import "clawbench/internal/upgrade"

// The self-upgrade flow lives in internal/upgrade. These forwarders keep the
// service.Xxx names the handlers and cmd/server already use.
var (
	CheckForUpgradeInfo        = upgrade.CheckForUpgradeInfo
	CheckForUpgrade            = upgrade.CheckForUpgrade
	PerformUpgrade             = upgrade.PerformUpgrade
	CancelUpgrade              = upgrade.CancelUpgrade
	GetUpgradeState            = upgrade.GetUpgradeState
	SetUpgradeState            = upgrade.SetUpgradeState
	CleanStaleUpgradeTempDirs  = upgrade.CleanStaleUpgradeTempDirs
	WriteSelfPath              = upgrade.WriteSelfPath
	ReadSelfPath               = upgrade.ReadSelfPath
	ResolveSelfBinary          = upgrade.ResolveSelfBinary
	ResolveRestartBinary       = upgrade.ResolveRestartBinary
	FetchDesktopLatest         = upgrade.FetchDesktopLatest
	IsUpgradeInProgress        = upgrade.IsUpgradeInProgress
	CheckInstallDirWritable    = upgrade.CheckInstallDirWritable
	IsDocker                   = upgrade.IsDocker
	ReadSkippedUpgradeVersion  = upgrade.ReadSkippedUpgradeVersion
	WriteSkippedUpgradeVersion = upgrade.WriteSkippedUpgradeVersion
	IntegratedDesktopDownloads = upgrade.IntegratedDesktopDownloads
	IntegratedDesktopChecksums = upgrade.IntegratedDesktopChecksums
	ErrSkippedVersionInvalid   = upgrade.ErrSkippedVersionInvalid

	SetUpgradeShutdownFunc = upgrade.SetUpgradeShutdownFunc
	SetUpgradeIsSupervised = upgrade.SetUpgradeIsSupervised
	SetUpgradeRestartFunc  = upgrade.SetUpgradeRestartFunc
)

type (
	DesktopLatestResult = upgrade.DesktopLatestResult
	UpgradeInfo         = upgrade.UpgradeInfo
	UpgradeState        = upgrade.UpgradeState
	UpgradePhase        = upgrade.UpgradePhase
)

var (
	UpgradePhaseIdle                = upgrade.UpgradePhaseIdle
	UpgradePhaseDownloading         = upgrade.UpgradePhaseDownloading
	UpgradePhaseFailed              = upgrade.UpgradePhaseFailed
	UpgradeErrInstallDirNotWritable = upgrade.UpgradeErrInstallDirNotWritable
)

func init() { upgrade.SetBroadcaster(upgrade.DefaultBroadcaster()) }
