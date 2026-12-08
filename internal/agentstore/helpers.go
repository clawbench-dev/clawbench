package agentstore

import (
	"strings"

	"clawbench/internal/model"
)

// jsonNull is how an absent JSON column reads back: the literal "null" rather
// than an empty string. Both forms mean "not set".
const jsonNull = "null"

// groupUserTarget is the display name the group-chat "user" participant uses.
// An empty configured nickname falls back to the shipped default, matching the
// name the group store writes on the user's member row.
func groupUserTarget() string {
	if n := strings.TrimSpace(model.UserNickname); n != "" {
		return n
	}
	return model.DefaultUserNickname
}
