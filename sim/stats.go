package sim

// Stats counts what happened to riders in one fleet.
type Stats struct {
	Asked   int       // riders who asked for a car
	Picked  int       // riders a car reached
	Done    int       // riders dropped at their destination
	GaveUp  int       // riders who waited for a car until their patience ran out
	WaitMs  int64     // total wait, from asking to the car arriving, of riders picked up
	EmptyDm int64     // driven without a passenger to reach riders
	hist    [61]int32 // riders picked up, by minutes waited (the last bucket is 60 or more)
}

// AvgWait is the average wait in seconds of riders who were picked up.
func (s *Stats) AvgWait() float64 {
	if s.Picked == 0 {
		return 0
	}
	return float64(s.WaitMs) / float64(s.Picked) / 1000
}

// GaveUpShare is the share of riders who gave up, of those whose wait is over.
func (s *Stats) GaveUpShare() float64 {
	if s.Picked+s.GaveUp == 0 {
		return 0
	}
	return float64(s.GaveUp) / float64(s.Picked+s.GaveUp)
}

// EmptyKmPerPickup is how far a car drove empty, on average, to reach a rider.
func (s *Stats) EmptyKmPerPickup() float64 {
	if s.Picked == 0 {
		return 0
	}
	return float64(s.EmptyDm) / 10000 / float64(s.Picked)
}

// WaitShareUnder is the share of picked-up riders who waited less than min minutes.
func (s *Stats) WaitShareUnder(min int) float64 {
	if s.Picked == 0 {
		return 0
	}
	n := 0
	for m := 0; m < min && m < len(s.hist); m++ {
		n += int(s.hist[m])
	}
	return float64(n) / float64(s.Picked)
}

func (s *Stats) picked(waitMs, emptyDm int64) {
	s.Picked++
	s.WaitMs += waitMs
	s.EmptyDm += emptyDm
	s.hist[min(waitMs/60000, int64(len(s.hist)-1))]++
}

// window keeps the last span of city time, for the live page's "right now" figures.
type window struct {
	span   int64
	events []event
	head   int
}

type event struct {
	at      int64
	kind    uint8 // 0 asked, 1 picked up, 2 gave up
	waitMs  int64
	emptyDm int64
}

func (w *window) add(e event) {
	w.events = append(w.events, e)
}

// prune drops events that ended before the window ending at now. A later
// call for a later time only drops more, so pruning never changes a sum.
func (w *window) prune(now int64) {
	for w.head < len(w.events) && w.events[w.head].at < now-w.span {
		w.head++
	}
	if w.head > 4096 && w.head*2 > len(w.events) {
		w.events = append(w.events[:0], w.events[w.head:]...)
		w.head = 0
	}
}

// sum adds up the events inside the window ending at now.
func (w *window) sum(now int64) Stats {
	w.prune(now)
	var s Stats
	for _, e := range w.events[w.head:] {
		switch e.kind {
		case 0:
			s.Asked++
		case 1:
			s.picked(e.waitMs, e.emptyDm)
		case 2:
			s.GaveUp++
		}
	}
	return s
}
