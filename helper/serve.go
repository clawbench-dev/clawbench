package main

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"os"
)

// serve keeps the embedding model loaded and answers one JSON request per line.
// The server holds a single process for the voice-input gate: loading the model
// per utterance would add ~400 ms to every sentence.
type serveRequest struct {
	Cmd     string  `json:"cmd"`
	Model   string  `json:"model"`
	Threads int     `json:"threads"`
	Rate    int     `json:"rate"`
	PCM     string  `json:"pcm"` // base64 of little-endian int16 samples
	Start   float64 `json:"start"`
	End     float64 `json:"end"`
}

type serveResponse struct {
	OK     bool      `json:"ok"`
	Error  string    `json:"error,omitempty"`
	Vector []float32 `json:"vector,omitempty"`
}

func runServe(args []string) error {
	var req serveRequest
	_ = req
	dec := json.NewDecoder(os.Stdin)
	enc := json.NewEncoder(os.Stdout)
	engines := map[string]*engine{}
	defer func() {
		for _, e := range engines {
			e.close()
		}
	}()

	for {
		var in serveRequest
		if err := dec.Decode(&in); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		out := serveResponse{}
		if in.Cmd != "embed" {
			out.Error = "unknown command"
		} else if in.Model == "" {
			out.Error = "missing model"
		} else if in.Threads <= 0 {
			in.Threads = 2
		} else {
			e, ok := engines[in.Model]
			if !ok {
				var err error
				e, err = openEngine(in.Model, in.Threads)
				if err != nil {
					out.Error = err.Error()
				} else {
					engines[in.Model] = e
				}
			}
			if out.Error == "" {
				rate := in.Rate
				if rate == 0 {
					rate = audioRate
				}
				samples, err := decodePCM(in.PCM)
				if err != nil {
					out.Error = err.Error()
				} else if lo, hi, err := clampRange(len(samples), rate, in.Start, in.End); err != nil {
					out.Error = err.Error()
				} else if v, err := e.embed(samples[lo:hi], rate); err != nil {
					out.Error = err.Error()
				} else {
					out.OK = true
					out.Vector = v
				}
			}
		}
		if err := enc.Encode(out); err != nil {
			return err
		}
	}
}

func decodePCM(s string) ([]float32, error) {
	if s == "" {
		return nil, errors.New("empty pcm")
	}
	raw, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return nil, err
	}
	if len(raw)%2 != 0 {
		return nil, errors.New("odd pcm length")
	}
	out := make([]float32, len(raw)/2)
	for i := range out {
		out[i] = float32(int16(binary.LittleEndian.Uint16(raw[i*2:]))) / 32768
	}
	return out, nil
}
