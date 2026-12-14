// Command proof plays many seeded hours of the city with both fleets and
// reports how they compare. CI runs it on every push and the page shows the
// result, with the run and commit it came from.
//
//	go run ./cmd/proof -runs 40 -out proof.json
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"math"
	"os"
	"runtime"
	"sort"
	"sync"
	"time"

	"github.com/CheePheng/Flagdown/city"
	"github.com/CheePheng/Flagdown/sim"
)

type scenario struct {
	Key   string         `json:"key"`
	Title string         `json:"title"`
	Cond  sim.Conditions `json:"-"`
}

var scenarios = []scenario{
	{"ordinary", "An ordinary hour", sim.Conditions{}},
	{"rush", "Rush hour", sim.Conditions{Rush: true}},
	{"rain", "Rush hour in the rain", sim.Conditions{Rush: true, Rain: true}},
}

// fleetRun is one fleet's result in one seeded hour.
type fleetRun struct {
	Asked, Picked, GaveUp int
	AvgWait               float64 // seconds
	GaveUpShare           float64
	EmptyKm               float64 // per pickup
	Under5                float64 // share picked up within 5 minutes
}

type runResult struct {
	seed   uint64
	fleets [2]fleetRun
	busy   float64 // share of car time spent on rides, nearest fleet
}

// Summary is one figure across all runs: the mean and a 95% interval.
type Summary struct {
	Mean float64 `json:"mean"`
	Lo   float64 `json:"lo"`
	Hi   float64 `json:"hi"`
}

func summarise(xs []float64) Summary {
	n := float64(len(xs))
	var m float64
	for _, x := range xs {
		m += x
	}
	m /= n
	var v float64
	for _, x := range xs {
		v += (x - m) * (x - m)
	}
	half := 0.0
	if n > 1 {
		half = 1.96 * math.Sqrt(v/(n-1)/n)
	}
	return Summary{round(m), round(m - half), round(m + half)}
}

func round(x float64) float64 { return math.Round(x*1000) / 1000 }

type FleetSummary struct {
	AvgWaitSec    Summary `json:"avg_wait_sec"`
	GaveUpShare   Summary `json:"gave_up_share"`
	EmptyKm       Summary `json:"empty_km_per_pickup"`
	Under5Share   Summary `json:"picked_within_5_min_share"`
	RidersPerHour float64 `json:"riders_per_hour"`
	PickedPerHour float64 `json:"picked_per_hour"`
}

type ScenarioResult struct {
	scenario
	Nearest  FleetSummary `json:"nearest"`
	Together FleetSummary `json:"together"`
	// Paired across runs: how much "together" changes each figure, in percent of "nearest".
	WaitChangePct   Summary `json:"wait_change_pct"`
	EmptyChangePct  Summary `json:"empty_km_change_pct"`
	GaveUpChangePts Summary `json:"gave_up_change_points"`
	TogetherWins    int     `json:"together_shorter_wait_runs"`
	Runs            int     `json:"runs"`
	BusyShare       float64 `json:"cars_busy_share"`
}

type Report struct {
	Generated string           `json:"generated"`
	Commit    string           `json:"commit,omitempty"`
	RunURL    string           `json:"run_url,omitempty"`
	GoVersion string           `json:"go_version"`
	Runs      int              `json:"runs"`
	Minutes   int              `json:"minutes"`
	WarmUp    int              `json:"warm_up_minutes"`
	Cars      int              `json:"cars_per_fleet"`
	PerMinute float64          `json:"riders_per_minute_ordinary"`
	Junctions int              `json:"junctions"`
	Seconds   float64          `json:"seconds_to_run"`
	Scenarios []ScenarioResult `json:"scenarios"`
}

func main() {
	runs := flag.Int("runs", 40, "seeded hours per scenario")
	minutes := flag.Int("minutes", 60, "minutes measured in each run")
	warm := flag.Int("warmup", 60, "minutes played before measuring (the gap takes about an hour to settle: see -timeline)")
	cars := flag.Int("cars", 0, "cars per fleet (0: the page's number)")
	perMin := flag.Float64("perminute", 0, "riders per minute in an ordinary hour (0: the page's number)")
	out := flag.String("out", "", "write the report as JSON here")
	only := flag.String("only", "", "run just this scenario")
	timeline := flag.Bool("timeline", false, "print what the page's live figures (the last ten minutes) show as each city starts up, averaged over -runs cities")
	startBusy := flag.Float64("startbusy", -1, "share of cars already carrying a rider at the start (-1: the page's number)")
	flag.Parse()
	log.SetFlags(0)

	start := time.Now()
	c := city.Default()
	base := sim.DefaultConfig(0)
	if *cars > 0 {
		base.Cars = *cars
	}
	if *perMin > 0 {
		base.PerMinute = *perMin
	}
	if *startBusy >= 0 {
		base.StartBusy = *startBusy
	}
	if *timeline {
		showTimeline(c, base, *only, *runs)
		return
	}
	rep := Report{
		Generated: time.Now().UTC().Format(time.RFC3339),
		Commit:    os.Getenv("GITHUB_SHA"),
		GoVersion: runtime.Version(),
		Runs:      *runs, Minutes: *minutes, WarmUp: *warm,
		Cars: base.Cars, PerMinute: base.PerMinute, Junctions: len(c.Nodes),
	}
	if s, r, id := os.Getenv("GITHUB_SERVER_URL"), os.Getenv("GITHUB_REPOSITORY"), os.Getenv("GITHUB_RUN_ID"); id != "" {
		rep.RunURL = fmt.Sprintf("%s/%s/actions/runs/%s", s, r, id)
	}

	for _, sc := range scenarios {
		if *only != "" && sc.Key != *only {
			continue
		}
		results := make([]runResult, *runs)
		var wg sync.WaitGroup
		seeds := make(chan int)
		for range runtime.GOMAXPROCS(0) {
			wg.Go(func() {
				for i := range seeds {
					cfg := base
					cfg.Seed = uint64(i + 1)
					cfg.WarmUp = int64(*warm) * 60_000
					cfg.CountUntil = int64(*warm+*minutes) * 60_000
					results[i] = play(c, cfg, sc.Cond)
				}
			})
		}
		for i := range *runs {
			seeds <- i
		}
		close(seeds)
		wg.Wait()
		rep.Scenarios = append(rep.Scenarios, summariseScenario(sc, results, *minutes))
	}
	rep.Seconds = math.Round(time.Since(start).Seconds()*10) / 10

	for _, s := range rep.Scenarios {
		fmt.Printf("%-22s cars busy %3.0f%%  wait %5.1fs -> %5.1fs (%+.1f%% [%+.1f, %+.1f])  gave up %4.1f%% -> %4.1f%%  empty km %.2f -> %.2f (%+.1f%%)  together shorter in %d/%d\n",
			s.Title, s.BusyShare*100, s.Nearest.AvgWaitSec.Mean, s.Together.AvgWaitSec.Mean,
			s.WaitChangePct.Mean, s.WaitChangePct.Lo, s.WaitChangePct.Hi,
			s.Nearest.GaveUpShare.Mean*100, s.Together.GaveUpShare.Mean*100,
			s.Nearest.EmptyKm.Mean, s.Together.EmptyKm.Mean, s.EmptyChangePct.Mean,
			s.TogetherWins, s.Runs)
	}
	fmt.Printf("%d runs per scenario in %.1fs\n", *runs, rep.Seconds)
	if *out != "" {
		b, _ := json.MarshalIndent(rep, "", "  ")
		if err := os.WriteFile(*out, append(b, '\n'), 0o644); err != nil {
			log.Fatal(err)
		}
	}
}

// showTimeline prints what the page's live figures (the last ten minutes)
// show as a city starts up, averaged over several seeded cities, and in how
// many of them "together" is ahead by a tenth or more.
func showTimeline(c *city.City, base sim.Config, only string, runs int) {
	marks := []int64{5, 10, 15, 20, 25, 30, 45, 60, 90, 120}
	type mark struct {
		busy, jb, a, b float64
		ahead          int
	}
	for _, sc := range scenarios {
		if only != "" && sc.Key != only {
			continue
		}
		fmt.Println(sc.Title)
		sums := make([]mark, len(marks))
		var mu sync.Mutex
		var wg sync.WaitGroup
		for seed := range runs {
			wg.Go(func() {
				cfg := base
				cfg.Seed = uint64(seed + 1)
				w := sim.New(c, cfg)
				w.SetConditions(sc.Cond)
				for i, m := range marks {
					for w.Now < m*60_000 {
						w.Step()
					}
					a, b := w.Recent(w.Fleets[0]), w.Recent(w.Fleets[1])
					f := w.Fleets[0]
					jb := 0
					for _, car := range f.Cars {
						if c.Side[car.Node] == 0 {
							jb++
						}
					}
					mu.Lock()
					s := &sums[i]
					s.busy += float64(len(f.Cars)-f.FreeCars()) / float64(len(f.Cars))
					s.jb += float64(jb)
					s.a += a.AvgWait()
					s.b += b.AvgWait()
					if b.AvgWait() <= 0.9*a.AvgWait() {
						s.ahead++
					}
					mu.Unlock()
				}
			})
		}
		wg.Wait()
		n := float64(runs)
		for i, m := range marks {
			s := sums[i]
			fmt.Printf("  %3d min  busy %3.0f%%  in JB %3.0f  wait %5.1fs vs %5.1fs (%+5.1f%%)  together ahead by 10%%+ in %d/%d\n",
				m, 100*s.busy/n, s.jb/n, s.a/n, s.b/n, 100*(s.b-s.a)/s.a, s.ahead, runs)
		}
	}
}

// play runs one seeded hour: warm up, measure, then let every counted rider
// either get a car or give up.
func play(c *city.City, cfg sim.Config, cond sim.Conditions) runResult {
	w := sim.New(c, cfg)
	w.SetConditions(cond)
	end := cfg.CountUntil + 20*60_000
	var busySteps, carSteps int64
	for w.Now < end {
		w.Step()
		if w.Now >= cfg.WarmUp && w.Now < cfg.CountUntil {
			f := w.Fleets[sim.Nearest]
			busySteps += int64(len(f.Cars) - f.FreeCars())
			carSteps += int64(len(f.Cars))
		}
	}
	res := runResult{seed: cfg.Seed, busy: float64(busySteps) / float64(carSteps)}
	for k, f := range w.Fleets {
		t := f.Total
		res.fleets[k] = fleetRun{
			Asked: t.Asked, Picked: t.Picked, GaveUp: t.GaveUp,
			AvgWait: t.AvgWait(), GaveUpShare: t.GaveUpShare(), EmptyKm: t.EmptyKmPerPickup(), Under5: t.WaitShareUnder(5),
		}
	}
	return res
}

func summariseScenario(sc scenario, rs []runResult, minutes int) ScenarioResult {
	sort.Slice(rs, func(i, j int) bool { return rs[i].seed < rs[j].seed })
	out := ScenarioResult{scenario: sc, Runs: len(rs)}
	fleet := func(k int) FleetSummary {
		var wait, gave, empty, under, asked, picked []float64
		for _, r := range rs {
			f := r.fleets[k]
			wait = append(wait, f.AvgWait)
			gave = append(gave, f.GaveUpShare)
			empty = append(empty, f.EmptyKm)
			under = append(under, f.Under5)
			asked = append(asked, float64(f.Asked))
			picked = append(picked, float64(f.Picked))
		}
		perHour := 60 / float64(minutes)
		return FleetSummary{
			AvgWaitSec: summarise(wait), GaveUpShare: summarise(gave), EmptyKm: summarise(empty), Under5Share: summarise(under),
			RidersPerHour: round(summarise(asked).Mean * perHour), PickedPerHour: round(summarise(picked).Mean * perHour),
		}
	}
	out.Nearest, out.Together = fleet(0), fleet(1)
	var waitPct, emptyPct, gavePts, busy []float64
	for _, r := range rs {
		a, b := r.fleets[0], r.fleets[1]
		waitPct = append(waitPct, 100*(b.AvgWait-a.AvgWait)/a.AvgWait)
		emptyPct = append(emptyPct, 100*(b.EmptyKm-a.EmptyKm)/a.EmptyKm)
		gavePts = append(gavePts, 100*(b.GaveUpShare-a.GaveUpShare))
		busy = append(busy, r.busy)
		if b.AvgWait < a.AvgWait {
			out.TogetherWins++
		}
	}
	out.WaitChangePct, out.EmptyChangePct, out.GaveUpChangePts = summarise(waitPct), summarise(emptyPct), summarise(gavePts)
	out.BusyShare = summarise(busy).Mean
	return out
}
