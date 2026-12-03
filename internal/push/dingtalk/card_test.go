package dingtalk

import (
	"errors"
	"strings"
	"testing"
)

// DingTalk answers card create with HTTP 200 even when the card never landed,
// so the report inside the body is the only proof anyone can see it. The
// mainline rules are stricter than "any space succeeded": exactly ONE result,
// into the requested space, echoing the requested outTrackId, with a carrier
// id to trace. A card booked as delivered while nobody received it leaves a
// question, an approval, or a streaming ledger claiming coverage nobody can
// see.
const okReceipt = `{"success":true,"result":{"outTrackId":"t1","deliverResults":[{"spaceType":"IM_ROBOT","spaceId":"u1","success":true,"carrierId":"c1"}]}}`

func TestCheckCreateReceipt(t *testing.T) {
	tests := []struct {
		name    string
		target  chatTarget
		body    string
		wantErr bool
	}{
		{
			name:   "full receipt into the robot space",
			target: userTarget("u1"),
			body:   okReceipt,
		},
		{
			name:   "full receipt into a group space",
			target: chatTarget{userID: "u1", conversationID: "g9"},
			body:   `{"success":true,"result":{"outTrackId":"t1","deliverResults":[{"spaceType":"IM_GROUP","spaceId":"g9","success":true,"carrierId":"c1"}]}}`,
		},
		{
			name:    "success envelope missing",
			target:  userTarget("u1"),
			body:    `{"result":{"outTrackId":"t1","deliverResults":[{"spaceType":"IM_ROBOT","spaceId":"u1","success":true,"carrierId":"c1"}]}}`,
			wantErr: true,
		},
		{
			name:    "outTrackId echo mismatch",
			target:  userTarget("u1"),
			body:    `{"success":true,"result":{"outTrackId":"other","deliverResults":[{"spaceType":"IM_ROBOT","spaceId":"u1","success":true,"carrierId":"c1"}]}}`,
			wantErr: true,
		},
		{
			// The relaxed rule ("any space succeeded") is what let half
			// failures through: a second refused space means the request
			// named the wrong space somewhere.
			name:    "two deliver results",
			target:  userTarget("u1"),
			body:    `{"success":true,"result":{"outTrackId":"t1","deliverResults":[{"spaceType":"IM_ROBOT","spaceId":"u1","success":true,"carrierId":"c1"},{"spaceType":"IM_GROUP","spaceId":"g9","success":false}]}}`,
			wantErr: true,
		},
		{
			name:    "refused space",
			target:  userTarget("u1"),
			body:    `{"success":true,"result":{"outTrackId":"t1","deliverResults":[{"spaceType":"IM_ROBOT","spaceId":"u1","success":false,"errorMsg":"robot not installed"}]}}`,
			wantErr: true,
		},
		{
			name:    "space echo mismatch",
			target:  userTarget("u1"),
			body:    `{"success":true,"result":{"outTrackId":"t1","deliverResults":[{"spaceType":"IM_ROBOT","spaceId":"someone-else","success":true,"carrierId":"c1"}]}}`,
			wantErr: true,
		},
		{
			name:    "no carrier id",
			target:  userTarget("u1"),
			body:    `{"success":true,"result":{"outTrackId":"t1","deliverResults":[{"spaceType":"IM_ROBOT","spaceId":"u1","success":true}]}}`,
			wantErr: true,
		},
		{
			name:    "no report at all",
			target:  userTarget("u1"),
			body:    `{"success":true,"result":{}}`,
			wantErr: true,
		},
		{
			name:    "unreadable shape cannot certify delivery",
			target:  userTarget("u1"),
			body:    `not json`,
			wantErr: true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := checkCreateReceipt(tc.target, "t1", []byte(tc.body))
			if tc.wantErr && err == nil {
				t.Errorf("want an error for %s", tc.body)
			}
			if !tc.wantErr && err != nil {
				t.Errorf("want success, got %v", err)
			}
		})
	}
}

func TestCheckCreateReceiptNamesReason(t *testing.T) {
	err := checkCreateReceipt(userTarget("u1"), "t1", []byte(
		`{"success":true,"result":{"outTrackId":"t1","deliverResults":[{"spaceType":"IM_ROBOT","spaceId":"u1","success":false,"errorMsg":"robot not installed"}]}}`))
	if err == nil {
		t.Fatal("want an error")
	}
	if got := err.Error(); !strings.Contains(got, "robot not installed") {
		t.Errorf("error should carry DingTalk's reason, got %q", got)
	}
	if !errors.Is(err, ErrCardRejected) {
		t.Errorf("refusal must be ErrCardRejected, got %v", err)
	}
}

// A streaming/update frame answered success:true with result:false (or no
// result flag at all) is the platform refusing the frame. Booking it as
// landed is how a card freezes on 处理中… while every caller believes the
// answer streamed.
func TestCheckUpdateReceipt(t *testing.T) {
	tests := []struct {
		name    string
		body    string
		wantErr bool
	}{
		{"accepted frame", `{"success":true,"result":true}`, false},
		{"half-failed frame", `{"success":true,"result":false}`, true},
		{"success without result", `{"success":true}`, true},
		{"empty envelope", `{}`, true},
		{"refused with code", `{"success":false,"code":"Forbidden","message":"nope"}`, true},
		{"unreadable", `not json`, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := decodeUpdateReceipt("stream", []byte(tc.body))
			if tc.wantErr && err == nil {
				t.Errorf("want an error for %s", tc.body)
			}
			if !tc.wantErr && err != nil {
				t.Errorf("want success, got %v", err)
			}
		})
	}
}
