// Command snapshot saves the city the page opens on (sim.StartCity) for the
// WebAssembly engine to embed. scripts/engine.mjs runs it before building the
// engine; it takes a few seconds.
package main

import (
	"flag"
	"fmt"
	"log"
	"os"

	"github.com/CheePheng/Flagdown/city"
	"github.com/CheePheng/Flagdown/sim"
)

func main() {
	out := flag.String("out", "cmd/engine/start.snap", "where to write the snapshot")
	flag.Parse()
	log.SetFlags(0)
	w := sim.StartCity(city.Default())
	b := w.Save()
	if err := os.WriteFile(*out, b, 0o644); err != nil {
		log.Fatal(err)
	}
	near, together := w.Recent(w.Fleets[sim.Nearest]), w.Recent(w.Fleets[sim.Together])
	fmt.Printf("%s: %d KB, %d min of rush hour; last ten minutes' wait %.0fs nearest car, %.0fs together\n",
		*out, len(b)/1024, w.Now/60_000, near.AvgWait(), together.AvgWait())
}
