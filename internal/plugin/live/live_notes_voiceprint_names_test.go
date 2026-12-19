package live

import (
	"testing"

	"clawbench/internal/livenotes"
	"clawbench/internal/model"
	"clawbench/internal/voiceprint"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The enrolled voice names the matching cluster and leaves everyone else with
// their numbered label: nothing is dropped.
func TestVoiceprintClusterNames_LabelsTheEnrolledCluster(t *testing.T) {
	prevSamples, prevEmbed := clusterSamples, clusterEmbed
	t.Cleanup(func() { clusterSamples, clusterEmbed = prevSamples, prevEmbed })
	prevLang := model.Language
	t.Cleanup(func() { model.Language = prevLang })
	model.Language = "zh"

	clusterSamples = func() ([]voiceprint.Sample, error) {
		return []voiceprint.Sample{{IsSelf: true, Vector: []float32{1, 0, 0}}}, nil
	}
	clusterEmbed = func(pcm []byte, _ int) ([]float32, error) {
		// First window is cluster 0, second is cluster 1 (see the fixture).
		if pcm[0] == 0x01 {
			return []float32{1, 0, 0}, nil
		}
		return []float32{0, 1, 0}, nil
	}

	const rate = 16000
	pcm := make([]byte, 6*rate*2)
	for i := 0; i < 3*rate*2; i += 2 {
		pcm[i] = 0x01
	}
	res := voiceprint.DiarizeResult{Segments: []voiceprint.Segment{
		{Start: 0, End: 3, Speaker: 0},
		{Start: 3, End: 6, Speaker: 1},
	}}
	names := voiceprintClusterNames(pcm, rate, res)
	require.Len(t, names, 1)
	assert.Equal(t, "我", names[0])
}

// A voice that does not match anything must not be renamed: the transcript
// keeps the generic speaker label.
func TestVoiceprintClusterNames_NoMatchLeavesLabelsAlone(t *testing.T) {
	prevSamples, prevEmbed := clusterSamples, clusterEmbed
	t.Cleanup(func() { clusterSamples, clusterEmbed = prevSamples, prevEmbed })

	clusterSamples = func() ([]voiceprint.Sample, error) {
		return []voiceprint.Sample{{IsSelf: true, Vector: []float32{1, 0, 0}}}, nil
	}
	clusterEmbed = func([]byte, int) ([]float32, error) {
		return []float32{0, 1, 0}, nil
	}

	const rate = 16000
	pcm := make([]byte, 6*rate*2)
	res := voiceprint.DiarizeResult{Segments: []voiceprint.Segment{{Start: 0, End: 6, Speaker: 0}}}
	assert.Empty(t, voiceprintClusterNames(pcm, rate, res))
}

// A single-cluster channel that clearly matches is still named: the split can
// have produced one speaker and that one may be the user.
func TestVoiceprintClusterNames_SingleCluster(t *testing.T) {
	prevSamples, prevEmbed := clusterSamples, clusterEmbed
	t.Cleanup(func() { clusterSamples, clusterEmbed = prevSamples, prevEmbed })
	prevLang := model.Language
	t.Cleanup(func() { model.Language = prevLang })
	model.Language = "zh"

	clusterSamples = func() ([]voiceprint.Sample, error) {
		return []voiceprint.Sample{{IsSelf: true, Vector: []float32{1, 0, 0}}}, nil
	}
	clusterEmbed = func([]byte, int) ([]float32, error) { return []float32{1, 0, 0}, nil }

	const rate = 16000
	pcm := make([]byte, 4*rate*2)
	names := voiceprintClusterNames(pcm, rate, voiceprint.DiarizeResult{
		Segments: []voiceprint.Segment{{Start: 0, End: 4, Speaker: 0}},
	})
	assert.Equal(t, map[int]string{0: "我"}, names)
}

// Two clusters scoring exactly the same against the enrolled sample must name
// the same one every run. The winner used to be whichever cluster the map
// happened to yield first, so two runs over identical audio could put the user's
// name on different speakers — and the transcript rows storing that label
// differed with it. Smallest cluster id wins.
func TestAnalyzeClusters_ScoreTieIsDeterministic(t *testing.T) {
	prevSamples, prevEmbed := clusterSamples, clusterEmbed
	t.Cleanup(func() { clusterSamples, clusterEmbed = prevSamples, prevEmbed })
	prevLang := model.Language
	t.Cleanup(func() { model.Language = prevLang })
	model.Language = "zh"

	clusterSamples = func() ([]voiceprint.Sample, error) {
		return []voiceprint.Sample{{IsSelf: true, Vector: []float32{1, 0, 0}}}, nil
	}
	// Both clusters embed to the identical vector: the scores tie exactly.
	clusterEmbed = func([]byte, int) ([]float32, error) { return []float32{1, 0, 0}, nil }

	const rate = 16000
	pcm := make([]byte, 6*rate*2)
	for i := 0; i < 3*rate*2; i += 2 {
		pcm[i] = 0x01
	}
	for i := 3 * rate * 2; i < 6*rate*2; i += 2 {
		pcm[i] = 0x02
	}
	res := voiceprint.DiarizeResult{Segments: []voiceprint.Segment{
		{Start: 0, End: 3, Speaker: 0},
		{Start: 3, End: 6, Speaker: 1},
	}}

	firstNames, firstGroups := analyzeClusters(pcm, rate, res)
	require.Equal(t, map[int]string{0: "我"}, firstNames, "the smallest cluster id wins the tie")
	require.Equal(t, map[int]int{0: 0, 1: 1}, firstGroups)
	for run := 2; run <= 32; run++ {
		names, groups := analyzeClusters(pcm, rate, res)
		require.Equal(t, firstNames, names, "run %d named a different cluster", run)
		require.Equal(t, firstGroups, groups, "run %d grouped differently", run)
	}
}

// A helper failure must leave the labels alone, not name an arbitrary cluster.
func TestVoiceprintClusterNames_EmbedFailureKeepsLabels(t *testing.T) {
	prevSamples, prevEmbed := clusterSamples, clusterEmbed
	t.Cleanup(func() { clusterSamples, clusterEmbed = prevSamples, prevEmbed })

	clusterSamples = func() ([]voiceprint.Sample, error) {
		return []voiceprint.Sample{{IsSelf: true, Vector: []float32{1, 0, 0}}}, nil
	}
	clusterEmbed = func([]byte, int) ([]float32, error) { return nil, assert.AnError }

	const rate = 16000
	pcm := make([]byte, 4*rate*2)
	assert.Empty(t, voiceprintClusterNames(pcm, rate, voiceprint.DiarizeResult{
		Segments: []voiceprint.Segment{{Start: 0, End: 4, Speaker: 0}},
	}))
}

// No enrolled samples: the naming pass is skipped entirely.
func TestVoiceprintClusterNames_NoSamples(t *testing.T) {
	prevSamples := clusterSamples
	t.Cleanup(func() { clusterSamples = prevSamples })
	clusterSamples = func() ([]voiceprint.Sample, error) { return nil, nil }

	assert.Empty(t, voiceprintClusterNames(make([]byte, 16000*2*4), 16000, voiceprint.DiarizeResult{
		Segments: []voiceprint.Segment{{Start: 0, End: 4, Speaker: 0}},
	}))
}

// Two clusters that sound alike share one label; the cluster named "我" is never
// merged with anything, even when it is similar.
func TestAnalyzeClusters_MergesSimilarClusters(t *testing.T) {
	prevSamples, prevEmbed := clusterSamples, clusterEmbed
	t.Cleanup(func() { clusterSamples, clusterEmbed = prevSamples, prevEmbed })
	prevLang := model.Language
	t.Cleanup(func() { model.Language = prevLang })
	model.Language = "zh"

	clusterSamples = func() ([]voiceprint.Sample, error) {
		return []voiceprint.Sample{{IsSelf: true, Vector: []float32{1, 0, 0}}}, nil
	}
	clusterEmbed = func(pcm []byte, _ int) ([]float32, error) {
		switch pcm[0] {
		case 0x01:
			return []float32{1, 0, 0}, nil
		case 0x02:
			return []float32{0.8, 0.6, 0}, nil
		default:
			return []float32{0.75, 0.65, 0}, nil
		}
	}

	const rate = 16000
	pcm := make([]byte, 12*rate*2)
	for i := 0; i < 3*rate*2; i += 2 {
		pcm[i] = 0x01
	}
	for i := 3 * rate * 2; i < 6*rate*2; i += 2 {
		pcm[i] = 0x02
	}
	for i := 6 * rate * 2; i < 12*rate*2; i += 2 {
		pcm[i] = 0x03
	}
	res := voiceprint.DiarizeResult{Segments: []voiceprint.Segment{
		{Start: 0, End: 3, Speaker: 0},
		{Start: 3, End: 6, Speaker: 1},
		{Start: 6, End: 12, Speaker: 2},
	}}
	names, groups := analyzeClusters(pcm, rate, res)
	assert.Equal(t, map[int]string{0: "我"}, names)
	assert.Equal(t, 1, groups[1])
	assert.Equal(t, 1, groups[2], "the two similar clusters share a label")
	assert.Equal(t, 0, groups[0], "the user's cluster is never merged")
}

// Two similar clusters must always end up under the same label, and that label
// must be the same on every run over the same audio. The union walks the sorted
// id pairs (when a cluster was named, every pair containing it is skipped) and
// makes the earlier cluster's group absorb the later one's
// (parent[find(b)] = find(a)), so the surviving representative is whatever root
// that walk leaves in place — NOT necessarily the smallest id.
//
// Example, and it only holds under two conditions: three clusters 0/1/2, none
// of them named, where 1-2 and 0-2 are similar while 0-1 is below the merge
// threshold. The sorted walk merges (0,2) first and then (1,2), which flips the
// representative to 1; the smallest id losing is the documented behavior
// there, not a requirement. Add a named cluster, or make 0-1 similar too, and
// the walk lands somewhere else.
//
// What the sorted walk does guarantee is that the result no longer depends on
// map order: taking the pair from map order let the same audio produce groups
// {0: 0, 1: 0} on one run and {0: 1, 1: 1} on the next. The transcript stores
// that label, so two runs over one recording disagreed about who spoke.
//
// This fixture has one mergeable pair and no chain: 0 and 1 are the only pair
// the walk merges, 0 comes first in the sorted walk, so its group absorbs 1 and
// the concrete output is {0: 0, 1: 0, 2: 2}. Cluster 2 is also above the 0.7
// merge threshold against 0 (cosine 0.8), so the exclusion is actually
// exercised: drop the skip and 2 joins the group, turning groups red as
// {0: 0, 1: 0, 2: 0}. That is what the assertion pins; it is not a "smallest id
// always wins" rule.
//
// A single call barely catches the map-order bug: the wrong output only shows up
// when map iteration reaches cluster 1 before cluster 0 — measured at roughly
// one run in eight — so one call is green about 87% of the time. That 1/8 is a
// property of this fixture, not a rate for map order in general: with three ids
// in one map bucket Go starts iterating at a random slot, so the order is a
// rotation of the insertion order and exactly one of the eight rotations is the
// wrong one. Add a fourth cluster and neither 1/8 nor (7/8)^32 still holds while
// this test keeps passing. That is why the older MergesSimilarClusters test,
// which calls analyzeClusters once, only goes red now and then. In the other
// seven starts the map version emits output byte-identical to the correct one,
// so no comparison of the result can tell the two apart; more rounds is the only
// lever against the map-order class that does not require restructuring the
// union. 32 rounds leave (7/8)^32, under 2%, of missing a regression. A version
// that deterministically picks the larger id goes red on the first run, so the
// loop is not the only line of defense.
func TestAnalyzeClusters_MergedPairRepresentativeFollowsSortedPairs(t *testing.T) {
	prevSamples, prevEmbed := clusterSamples, clusterEmbed
	t.Cleanup(func() { clusterSamples, clusterEmbed = prevSamples, prevEmbed })
	prevLang := model.Language
	t.Cleanup(func() { model.Language = prevLang })
	// wantNames is computed from the same localized label, so the language
	// cannot make this comparison fail; pin it only so a failure message prints
	// in one language instead of whatever another test in the package left
	// behind.
	model.Language = "zh"

	clusterSamples = func() ([]voiceprint.Sample, error) {
		return []voiceprint.Sample{{IsSelf: true, Vector: []float32{1, 0, 0}}}, nil
	}
	// Clusters 0 and 1 are similar enough to merge (cosine 0.96) but not equal,
	// so this stays clear of the score tie above. Cluster 2 embeds to the sample
	// vector: it scores 1.0, takes the name, and being the named cluster it is
	// excluded from merging.
	//
	// The dispatch below reads pcm[0], the first byte of the cluster's own first
	// segment (clusterClip concatenates only that cluster's segments, so this is
	// not the first byte of the recording). It works because 3s and 6s are 96000
	// and 192000 bytes, both even, and the fills below write only at even offsets
	// — the marker byte lands exactly on byte 0 of each clip. Make a segment
	// start at a non-integer second or change the fill stride and pcm[0] becomes
	// 0x00, which falls into default: cluster 1 would silently receive cluster
	// 2's vector and this test would keep passing while measuring something else.
	clusterEmbed = func(pcm []byte, _ int) ([]float32, error) {
		switch pcm[0] {
		case 0x01:
			return []float32{0.8, 0.6, 0}, nil
		case 0x02:
			return []float32{0.6, 0.8, 0}, nil
		default:
			return []float32{1, 0, 0}, nil
		}
	}

	const rate = 16000
	pcm := make([]byte, 9*rate*2)
	for i := 0; i < 3*rate*2; i += 2 {
		pcm[i] = 0x01
	}
	for i := 3 * rate * 2; i < 6*rate*2; i += 2 {
		pcm[i] = 0x02
	}
	for i := 6 * rate * 2; i < 9*rate*2; i += 2 {
		pcm[i] = 0x03
	}
	res := voiceprint.DiarizeResult{Segments: []voiceprint.Segment{
		{Start: 0, End: 3, Speaker: 0},
		{Start: 3, End: 6, Speaker: 1},
		{Start: 6, End: 9, Speaker: 2},
	}}

	wantNames := map[int]string{2: livenotes.LiveNotesSelfSpeaker()}
	// One mergeable pair, no chain: clusters 0 and 1 are the only pair the walk
	// merges. 0 comes first in the sorted walk, so its group absorbs 1 and the
	// shared label is 0. A version that took (1, 0) — map order, or an explicit
	// larger-id-wins — writes parent[0] = 1 and this map becomes {0: 1, 1: 1}.
	// With a chain the representative could legitimately be 1; see the comment
	// on this test.
	wantGroups := map[int]int{0: 0, 1: 0, 2: 2}

	names, groups := analyzeClusters(pcm, rate, res)
	require.Equal(t, wantNames, names, "the first run named a different cluster")
	require.Equal(t, wantGroups, groups, "the first run grouped differently")
	for run := 2; run <= 32; run++ {
		names, groups := analyzeClusters(pcm, rate, res)
		require.Equal(t, wantNames, names, "run %d named a different cluster", run)
		require.Equal(t, wantGroups, groups, "run %d grouped differently", run)
	}
}

// The name given to the enrolled voice is UI copy, not a literal. It is stored
// in live_notes_segments.speaker and printed verbatim as the speaker name (the
// meeting transcript and the public share page both print the stored string),
// so an English meeting must not end up with a Chinese pronoun as a name — and
// a zero-valued language (unit tests, a config that has not been loaded yet)
// must fall back to the product default rather than to English by accident.
func TestVoiceprintClusterNames_SelfLabelFollowsLocale(t *testing.T) {
	prevSamples, prevEmbed := clusterSamples, clusterEmbed
	t.Cleanup(func() { clusterSamples, clusterEmbed = prevSamples, prevEmbed })
	prevLang := model.Language
	t.Cleanup(func() { model.Language = prevLang })

	clusterSamples = func() ([]voiceprint.Sample, error) {
		return []voiceprint.Sample{{IsSelf: true, Vector: []float32{1, 0, 0}}}, nil
	}
	clusterEmbed = func([]byte, int) ([]float32, error) { return []float32{1, 0, 0}, nil }

	const rate = 16000
	res := voiceprint.DiarizeResult{Segments: []voiceprint.Segment{{Start: 0, End: 4, Speaker: 0}}}
	for _, tc := range []struct {
		language, want string
		why            string
	}{
		{language: "en", want: "Me", why: "the label is rendered, so it follows the UI language"},
		{language: "zh", want: "我", why: "the same label in Chinese"},
		{language: "", want: "我", why: "an unset language means the product default, not English"},
	} {
		model.Language = tc.language
		names := voiceprintClusterNames(make([]byte, 4*rate*2), rate, res)
		assert.Equal(t, tc.want, names[0], "language %q: %s", tc.language, tc.why)
	}
}
