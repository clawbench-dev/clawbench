//go:build linux

package main

import (
	"errors"
	"math"

	sherpa "github.com/k2-fsa/sherpa-onnx-go-linux/v2"
)

// engine owns one loaded embedding model. Keeping it alive is what makes the
// per-utterance check cheap: loading the 27 MB model costs ~400 ms, running it
// on a few seconds of audio costs tens of milliseconds.
type engine struct {
	ex *sherpa.SpeakerEmbeddingExtractor
}

func openEngine(model string, threads int) (*engine, error) {
	ex := sherpa.NewSpeakerEmbeddingExtractor(&sherpa.SpeakerEmbeddingExtractorConfig{
		Model: model, NumThreads: threads, Provider: "cpu",
	})
	if ex == nil {
		return nil, errors.New("failed to load speaker embedding model")
	}
	return &engine{ex: ex}, nil
}

func (e *engine) close() {
	if e != nil && e.ex != nil {
		sherpa.DeleteSpeakerEmbeddingExtractor(e.ex)
		e.ex = nil
	}
}

func (e *engine) embed(samples []float32, rate int) ([]float32, error) {
	stream := e.ex.CreateStream()
	defer sherpa.DeleteOnlineStream(stream)
	stream.AcceptWaveform(rate, samples)
	stream.InputFinished()
	if !e.ex.IsReady(stream) {
		return nil, errors.New("not enough audio for a speaker embedding")
	}
	v := e.ex.Compute(stream)
	if len(v) == 0 {
		return nil, errors.New("empty speaker embedding")
	}
	normalize(v)
	return v, nil
}

func embedding(model string, samples []float32, rate, threads int) ([]float32, error) {
	e, err := openEngine(model, threads)
	if err != nil {
		return nil, err
	}
	defer e.close()
	return e.embed(samples, rate)
}

func diarize(segModel, embModel string, samples []float32, rate, clusters int, threshold float64, threads int) ([]segment, error) {
	if rate != 16000 {
		return nil, errors.New("diarization needs 16 kHz audio")
	}
	if len(samples) == 0 {
		return nil, errors.New("empty audio")
	}
	sd := sherpa.NewOfflineSpeakerDiarization(&sherpa.OfflineSpeakerDiarizationConfig{
		Segmentation: sherpa.OfflineSpeakerSegmentationModelConfig{
			Pyannote: sherpa.OfflineSpeakerSegmentationPyannoteModelConfig{
				Model: segModel, WindowShiftRatio: 0.1,
			},
			NumThreads: threads, Provider: "cpu",
		},
		Embedding: sherpa.SpeakerEmbeddingExtractorConfig{
			Model: embModel, NumThreads: threads, Provider: "cpu",
		},
		Clustering:     sherpa.FastClusteringConfig{NumClusters: clusters, Threshold: float32(threshold)},
		MinDurationOn:  0.3,
		MinDurationOff: 0.5,
	})
	if sd == nil {
		return nil, errors.New("failed to load diarization models")
	}
	defer sherpa.DeleteOfflineSpeakerDiarization(sd)

	raw := sd.Process(samples)
	out := make([]segment, 0, len(raw))
	for _, s := range raw {
		out = append(out, segment{Start: float64(s.Start), End: float64(s.End), Speaker: s.Speaker})
	}
	return out, nil
}

func normalize(v []float32) {
	var sum float64
	for _, x := range v {
		sum += float64(x) * float64(x)
	}
	norm := math.Sqrt(sum)
	if norm == 0 {
		return
	}
	for i := range v {
		v[i] = float32(float64(v[i]) / norm)
	}
}
