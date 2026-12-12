package market

// InstallApp downloads and verifies an app package and returns the temp
// archive path plus the entry. The caller stages and commits it (that needs
// the app host, which lives in internal/handler); the temp file is the
// caller's to remove.
//
// Verification happens HERE and before anything touches the app directory: a
// package whose sha256 or size does not match is discarded, never staged.
func InstallApp(req InstallRequest) (archivePath string, entry AppIndexEntry, src Source, err error) {
	src, _, err = resolveDetailSource(KindApps, req.SourceID)
	if err != nil {
		return "", AppIndexEntry{}, Source{}, err
	}
	if src.Type != TypeAppIndex {
		return "", AppIndexEntry{}, Source{}, newErr(ErrConfig, src.ID, "not an app index source")
	}
	entry, zipURL, err := ResolveAppArchive(src, req.ID)
	if err != nil {
		return "", AppIndexEntry{}, Source{}, err
	}
	path, err := DownloadAppArchive(src, entry, zipURL)
	if err != nil {
		return "", AppIndexEntry{}, Source{}, err
	}
	return path, entry, src, nil
}

// RecordAppInstall writes the ledger row after the caller committed the app.
// A ledger failure never rolls the install back — the contract only records
// provenance and the app is already live.
func RecordAppInstall(src Source, entry AppIndexEntry) {
	writeLedger(KindApps, entry.ID, src.ID, entry.ID, entry.Version, entry.SHA256)
}
