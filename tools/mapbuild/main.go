// Command mapbuild turns OpenStreetMap roads around Johor Bahru and Singapore
// into the compact road graph the engine embeds (city/data/jbsg.city).
//
//	go run ./tools/mapbuild -fetch     download the roads into .cache/ (once)
//	go run ./tools/mapbuild            build city/data/jbsg.city from the download
//	go run ./tools/mapbuild -explore   list long bridges, to check the border crossings
//
// Map data © OpenStreetMap contributors, available under the Open Database License.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"sort"
	"strings"
)

type osmWay struct {
	Type     string                       `json:"type"`
	ID       int64                        `json:"id"`
	Nodes    []int64                      `json:"nodes"`
	Geometry []struct{ Lat, Lon float64 } `json:"geometry"`
	Tags     map[string]string            `json:"tags"`
}

func load(path string) ([]osmWay, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var doc struct {
		Elements []osmWay `json:"elements"`
	}
	if err := json.NewDecoder(f).Decode(&doc); err != nil {
		return nil, err
	}
	ways := doc.Elements[:0]
	for _, w := range doc.Elements {
		if w.Type == "way" && len(w.Nodes) >= 2 && len(w.Nodes) == len(w.Geometry) {
			ways = append(ways, w)
		}
	}
	return ways, nil
}

func main() {
	doFetch := flag.Bool("fetch", false, "download the roads from the Overpass API first")
	explore := flag.Bool("explore", false, "list long bridges and named crossings, then stop")
	grep := flag.String("grep", "", "list ways whose name or ref contains this text, then stop")
	cache := flag.String("cache", ".cache/osm-jbsg.json", "downloaded OSM JSON")
	out := flag.String("out", "city/data/jbsg.city", "road graph to write")
	flag.Parse()
	log.SetFlags(0)

	if *doFetch {
		if err := fetch(*cache); err != nil {
			log.Fatal(err)
		}
	}
	ways, err := load(*cache)
	if err != nil {
		log.Fatalf("read %s: %v (run with -fetch first)", *cache, err)
	}
	log.Printf("%d road ways", len(ways))

	if *explore {
		exploreBridges(ways)
		return
	}
	if *grep != "" {
		for _, w := range ways {
			name := w.Tags["name"] + " | " + w.Tags["name:en"] + " | " + w.Tags["ref"]
			if !strings.Contains(strings.ToLower(name), strings.ToLower(*grep)) {
				continue
			}
			a, b := w.Geometry[0], w.Geometry[len(w.Geometry)-1]
			fmt.Printf("%d\t%s\t%.4f,%.4f -> %.4f,%.4f\t%s\tbridge=%s oneway=%s\n", w.ID, w.Tags["highway"], a.Lat, a.Lon, b.Lat, b.Lon, name, w.Tags["bridge"], w.Tags["oneway"])
		}
		return
	}
	if err := build(ways, *out); err != nil {
		log.Fatal(err)
	}
}

func exploreBridges(ways []osmWay) {
	type row struct {
		id     int64
		name   string
		hw     string
		lat    float64
		lon    float64
		meters float64
	}
	var rows []row
	for _, w := range ways {
		if w.Tags["bridge"] == "" && w.Tags["man_made"] == "" && w.Tags["layer"] == "" {
			continue
		}
		m := 0.0
		for i := 1; i < len(w.Geometry); i++ {
			m += haversine(w.Geometry[i-1].Lat, w.Geometry[i-1].Lon, w.Geometry[i].Lat, w.Geometry[i].Lon)
		}
		if m < 400 {
			continue
		}
		mid := w.Geometry[len(w.Geometry)/2]
		rows = append(rows, row{w.ID, w.Tags["name"], w.Tags["highway"], mid.Lat, mid.Lon, m})
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].meters > rows[j].meters })
	for i, r := range rows {
		if i == 40 {
			break
		}
		fmt.Printf("%d\t%.0fm\t%.4f,%.4f\t%s\t%s\n", r.id, r.meters, r.lat, r.lon, r.hw, r.name)
	}
}
