package liveshare

import "testing"

func TestRoomTransportAndPriorityDefaults(t *testing.T) {
	r := &Room{}
	if r.Transport() != TransportTCP || r.Priority() != PriorityLatency {
		t.Fatalf("defaults = %q/%q", r.Transport(), r.Priority())
	}
}

func TestRoomSetTransportAndPriorityOnlyBeforeLive(t *testing.T) {
	r := &Room{}
	if !r.SetTransport("udp") || r.Transport() != TransportUDP {
		t.Fatal("transport not set")
	}
	if !r.SetPriority("quality") || r.Priority() != PriorityQuality {
		t.Fatal("priority not set")
	}
	// Unrecognized values fall back to the defaults rather than sticking.
	if !r.SetTransport("weird") || r.Transport() != TransportTCP {
		t.Fatalf("weird transport normalized to %q", r.Transport())
	}
	if !r.SetPriority("") || r.Priority() != PriorityLatency {
		t.Fatalf("empty priority normalized to %q", r.Priority())
	}

	// Once the publisher is reserved, both are immutable.
	r.publisherReserved = true
	if r.SetTransport("udp") {
		t.Fatal("transport changed on a reserved room")
	}
	if r.SetPriority("quality") {
		t.Fatal("priority changed on a reserved room")
	}
}

func TestViewerTransportReport(t *testing.T) {
	v := &Viewer{}
	if mode, _, _ := v.TransportInfo(); mode != "" {
		t.Fatalf("fresh viewer reported %q", mode)
	}
	v.SetTransport("tcp", true, false)
	if mode, relayed, fallback := v.TransportInfo(); mode != "tcp" || !relayed || fallback {
		t.Fatalf("got %q/%v/%v", mode, relayed, fallback)
	}
	// Invalid modes are ignored, leaving the last valid report in place.
	v.SetTransport("sctp", true, true)
	if mode, _, _ := v.TransportInfo(); mode != "tcp" {
		t.Fatalf("invalid mode overwrote report: %q", mode)
	}
}
