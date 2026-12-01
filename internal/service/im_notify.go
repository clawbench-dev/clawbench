package service

import "clawbench/internal/push"

// pushMessageToIM forwards a rendered title+body notification to the running IM
// channel.
//
// This is the one place that pairs "the message was accepted" with "drop the
// pending event": the pending copy exists so an offline Android client can
// recover a notification it missed, and once an IM channel has delivered it,
// replaying it on reconnect would raise the same reminder twice.
//
// The channel itself suppresses the send while a WS client is connected (the
// user is looking at the UI), which is what makes the split "page open ⇒ in-app
// card, page closed ⇒ IM" work without any extra decision here.
func pushMessageToIM(eventID, title, body string) {
	if push.Message(title, body) {
		_ = DeletePendingEvent(eventID)
	}
}
