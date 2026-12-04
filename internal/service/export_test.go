package service

// SetDataChangedBroadcasterForTest swaps the "data may have changed" broadcaster
// for one test and returns a restore function.
//
// The real one broadcasts over WebSocket; asserting the wiring (which statuses
// announce, with which project) through a live connection would test the
// transport instead of the decision.
func SetDataChangedBroadcasterForTest(fn func(projectPath, scope, appID, sessionID string)) func() {
	prev := dataChangedBroadcaster
	dataChangedBroadcaster = fn
	return func() { dataChangedBroadcaster = prev }
}
