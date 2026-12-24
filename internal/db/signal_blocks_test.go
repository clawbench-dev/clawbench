package db

import (
	"encoding/json"
)

func cbBlock(payload string) string { return "\n```cb-schedule\n" + payload + "\n```\n" }

func q(s string) string { b, _ := json.Marshal(s); return string(b) }

func gmPriv(text string, targets ...string) string {
	ts := "["
	for i, t := range targets {
		if i > 0 {
			ts += ","
		}
		ts += q(t)
	}
	ts += "]"
	return cbBlock(`{"schedule":"group-mention","data":{"targets":` + ts + `,"private":true,"text":` + q(text) + `}}`)
}
