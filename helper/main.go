// Command voiceprint-helper computes speaker embeddings and runs offline
// speaker diarization. It is built separately from the main server (cgo), and
// the server only ever talks to it through stdin/stdout-free CLI calls.
//
// Two subcommands:
//
//	embed   --model campplus.onnx --wav in.wav [--start 0 --end 3.0]
//	diarize --seg-model pyannote.onnx --emb-model campplus.onnx --wav in.wav
//
// Both print a single JSON object on stdout. Errors go to stderr and exit 1.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"sort"
)

type segment struct {
	Start   float64 `json:"start"`
	End     float64 `json:"end"`
	Speaker int     `json:"speaker"`
}

type embedResult struct {
	Vector []float32 `json:"vector"`
}

type diarizeResult struct {
	Segments []segment `json:"segments"`
	Speakers int       `json:"speakers"`
}

// buildVersion is stamped by the release build: -ldflags "-X main.buildVersion=0.110.0".
// Empty for a locally built helper; the server then accepts it as-is.
var buildVersion = ""

func main() {
	if len(os.Args) >= 2 && os.Args[1] == "--version" {
		fmt.Println(buildVersion)
		return
	}
	if len(os.Args) < 2 {
		usage()
	}
	var err error
	switch os.Args[1] {
	case "embed":
		err = runEmbed(os.Args[2:])
	case "diarize":
		err = runDiarize(os.Args[2:])
	case "serve":
		err = runServe(os.Args[2:])
	default:
		usage()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "voiceprint-helper:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: voiceprint-helper embed|diarize [flags]")
	os.Exit(2)
}

func runEmbed(args []string) error {
	fs := flag.NewFlagSet("embed", flag.ExitOnError)
	model := fs.String("model", "", "speaker embedding model (.onnx)")
	wav := fs.String("wav", "", "input wav (16 kHz mono 16-bit PCM)")
	start := fs.Float64("start", 0, "start second")
	end := fs.Float64("end", 0, "end second (0 = end of file)")
	threads := fs.Int("threads", 2, "inference threads")
	_ = fs.Parse(args)

	if *model == "" || *wav == "" {
		return errors.New("embed: --model and --wav are required")
	}
	audio, err := readWav(*wav)
	if err != nil {
		return err
	}
	lo, hi, err := clampRange(len(audio), audioRate, *start, *end)
	if err != nil {
		return err
	}
	vector, err := embedding(*model, audio[lo:hi], audioRate, *threads)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(embedResult{Vector: vector})
}

func runDiarize(args []string) error {
	fs := flag.NewFlagSet("diarize", flag.ExitOnError)
	segModel := fs.String("seg-model", "", "pyannote segmentation model (.onnx)")
	embModel := fs.String("emb-model", "", "speaker embedding model (.onnx)")
	wav := fs.String("wav", "", "input wav (16 kHz mono 16-bit PCM)")
	clusters := fs.Int("clusters", -1, "known speaker count (-1 = detect)")
	threshold := fs.Float64("threshold", 0.5, "clustering threshold")
	threads := fs.Int("threads", 2, "inference threads")
	_ = fs.Parse(args)

	if *segModel == "" || *embModel == "" || *wav == "" {
		return errors.New("diarize: --seg-model, --emb-model and --wav are required")
	}
	audio, err := readWav(*wav)
	if err != nil {
		return err
	}
	segs, err := diarize(*segModel, *embModel, audio, audioRate, *clusters, *threshold, *threads)
	if err != nil {
		return err
	}

	// Renumber by first appearance so the caller always gets 0..N-1.
	order := map[int]int{}
	for i := range segs {
		if _, ok := order[segs[i].Speaker]; !ok {
			order[segs[i].Speaker] = len(order)
		}
		segs[i].Speaker = order[segs[i].Speaker]
	}
	sort.Slice(segs, func(i, j int) bool { return segs[i].Start < segs[j].Start })

	return json.NewEncoder(os.Stdout).Encode(diarizeResult{Segments: segs, Speakers: len(order)})
}
