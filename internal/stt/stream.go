package stt

import "context"

// StreamOptions describes the live audio a caller is about to send.
type StreamOptions struct {
	// SampleRate/Channels/Bits describe the PCM the caller will Write.
	SampleRate int
	Channels   int
	Bits       int
	// Context is background text (e.g. what the user already typed) that helps
	// the model recognize the continuation. Empty means "no context".
	Context string
	// Hotwords are the spellings this session should prefer (project names,
	// product names, identifiers). Empty means "no preference".
	Hotwords []string
}

// StreamResult is one recognition update. Text is the whole transcript so far,
// not a delta, so callers can replace what they display instead of stitching
// fragments together.
//
// Utterance is the sentence the engine just closed, verbatim, and non-empty only
// on the update that closes it. It is the engine's own end-of-utterance signal
// (server VAD, `sentence_end`, `slice_type=2`), which is the one piece of
// structure a caller cannot reconstruct from Text: a growing string says nothing
// about where one person's sentence ended. A caller that stores lines should use
// it as the line boundary — guessing instead (silence, length) is what produced
// a transcript whose rows spanned several speakers.
//
// Err carries a failure reported by the engine (bad credentials, quota, a
// rejected frame). It is terminal: the session stops emitting after it, and
// callers must surface it instead of treating the empty text as a result.
type StreamResult struct {
	Text      string
	Utterance string
	Final     bool
	Err       error
}

// StreamingSTTProvider is implemented by engines that accept audio while the
// user is still speaking. Transcribe remains available for whole-file requests.
type StreamingSTTProvider interface {
	STTProvider
	OpenStream(ctx context.Context, opts StreamOptions) (StreamSession, error)
}

// StreamSession is one live recognition session.
//
// Write may block while the engine drains. Finish signals end-of-audio and lets
// the engine emit its final result. Results is closed once the session ends.
type StreamSession interface {
	Write(pcm []byte) error
	Finish() error
	Results() <-chan StreamResult
	Close()
	// Utterances reports whether this engine closes one utterance at a time and
	// fills StreamResult.Utterance. It is a capability, not an engine name: a
	// caller that stores lines has to know whether a line boundary comes from
	// the engine or has to be guessed, and only the session can answer.
	Utterances() bool
}
