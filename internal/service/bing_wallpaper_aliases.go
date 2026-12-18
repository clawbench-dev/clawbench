package service

import "clawbench/internal/wallpaper"

// The Bing daily-image worker now lives beside the image pipeline it feeds, in
// internal/wallpaper. It owns no session state.

type BingWallpaperWorker = wallpaper.BingWallpaperWorker

var (
	NewBingWallpaperWorker   = wallpaper.NewBingWallpaperWorker
	StartBingWallpaperWorker = wallpaper.StartBingWallpaperWorker
	StopBingWallpaperWorker  = wallpaper.StopBingWallpaperWorker
	TriggerBingSync          = wallpaper.TriggerBingSync
	SetPersistBingStateFn    = wallpaper.SetPersistBingStateFn
)
