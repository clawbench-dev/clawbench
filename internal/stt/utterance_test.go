package stt

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
)

// drainResults reads every result a session emits.
func drainResults(results <-chan StreamResult) []StreamResult {
	var out []StreamResult
	for res := range results {
		out = append(out, res)
	}
	return out
}

// utterancesOf keeps only the sentence boundaries, which is what a caller
// storing transcript lines acts on.
func utterancesOf(results []StreamResult) []string {
	var out []string
	for _, res := range results {
		if res.Utterance != "" {
			out = append(out, res.Utterance)
		}
	}
	return out
}

// The engines close one sentence at a time. That boundary has to survive the
// trip through this package: without it a caller storing transcript lines can
// only guess where a line ended, and a line that spans two speakers cannot be
// assigned to either of them.
func TestDoubaoReadLoop_ClosesOneUtterancePerSegment(t *testing.T) {
	session := &doubaoRealtimeSession{
		conn: &textConn{frames: [][]byte{
			[]byte(`{"type":"conversation.item.input_audio_transcription.partial","item_id":"i1","partial_transcript":"你"}`),
			[]byte(`{"type":"conversation.item.input_audio_transcription.completed","item_id":"i1","transcript":"你好。"}`),
			[]byte(`{"type":"conversation.item.input_audio_transcription.partial","item_id":"i2","partial_transcript":"世"}`),
			[]byte(`{"type":"conversation.item.input_audio_transcription.completed","item_id":"i2","transcript":"世界。"}`),
			// A repeated `completed` for a stored id is a revision of that same
			// sentence, not a new one.
			[]byte(`{"type":"conversation.item.input_audio_transcription.completed","item_id":"i2","transcript":"世界！"}`),
		}},
		results: make(chan StreamResult, 16),
		done:    make(chan struct{}),
		ctx:     context.Background(),
	}
	session.readLoop(session.ctx)

	assert.True(t, session.Utterances())
	assert.Equal(t, []string{"你好。", "世界。"}, utterancesOf(drainResults(session.results)),
		"each segment closes exactly once")
}

// A `completed` whose text the last `partial` already showed still ends the
// sentence: the text is unchanged but the boundary is new.
func TestDoubaoReadLoop_UnchangedTextStillClosesTheUtterance(t *testing.T) {
	session := &doubaoRealtimeSession{
		conn: &textConn{frames: [][]byte{
			[]byte(`{"type":"conversation.item.input_audio_transcription.partial","item_id":"i1","partial_transcript":"你好。"}`),
			[]byte(`{"type":"conversation.item.input_audio_transcription.completed","item_id":"i1","transcript":"你好。"}`),
		}},
		results: make(chan StreamResult, 16),
		done:    make(chan struct{}),
		ctx:     context.Background(),
	}
	session.readLoop(session.ctx)

	assert.Equal(t, []string{"你好。"}, utterancesOf(drainResults(session.results)))
}

func TestAlibabaStream_ClosesOneUtterancePerSentence(t *testing.T) {
	session := &alibabaStreamSession{
		conn: &textConn{frames: [][]byte{
			[]byte(`{"header":{"event":"result-generated"},"payload":{"output":{"sentence":{"text":"你好","sentence_end":false,"heartbeat":false}}}}`),
			[]byte(`{"header":{"event":"result-generated"},"payload":{"output":{"sentence":{"text":"你好。","sentence_end":true,"heartbeat":false}}}}`),
			[]byte(`{"header":{"event":"result-generated"},"payload":{"output":{"sentence":{"text":"世界。","sentence_end":true,"heartbeat":false}}}}`),
		}},
		results: make(chan StreamResult, 16),
		done:    make(chan struct{}),
		ctx:     context.Background(),
	}
	session.readLoop(session.ctx)

	assert.True(t, session.Utterances())
	assert.Equal(t, []string{"你好。", "世界。"}, utterancesOf(drainResults(session.results)),
		"only sentence_end closes a sentence")
}

func TestTencentStream_ClosesOneUtterancePerSentence(t *testing.T) {
	session := &tencentStreamSession{
		conn: &textConn{frames: [][]byte{
			[]byte(`{"code":0,"result":{"slice_type":1,"index":0,"voice_text_str":"你好"}}`),
			[]byte(`{"code":0,"result":{"slice_type":2,"index":0,"voice_text_str":"你好。"}}`),
			// The engine may resend a finalized sentence; that closes nothing.
			[]byte(`{"code":0,"result":{"slice_type":2,"index":0,"voice_text_str":"你好。"}}`),
			[]byte(`{"code":0,"result":{"slice_type":2,"index":1,"voice_text_str":"世界。"}}`),
		}},
		results: make(chan StreamResult, 16),
		done:    make(chan struct{}),
		ctx:     context.Background(),
	}
	session.readLoop(session.ctx)

	assert.True(t, session.Utterances())
	assert.Equal(t, []string{"你好。", "世界。"}, utterancesOf(drainResults(session.results)),
		"a repeated final index is the same sentence")
}
