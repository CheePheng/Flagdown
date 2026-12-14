package main

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// The area: Johor Bahru, the Strait of Johor and the whole of Singapore.
const bbox = "1.20,103.56,1.62,104.08"

// Roads a car can be dispatched on. Residential streets are left out: they
// multiply the data tenfold and a ride app's road graph at city scale does too.
const query = `[out:json][timeout:240];
way["highway"~"^(motorway|trunk|primary|secondary|tertiary)(_link)?$"](` + bbox + `);
out body geom;`

var endpoints = []string{
	"https://overpass-api.de/api/interpreter",
	"https://overpass.private.coffee/api/interpreter",
	"https://maps.mail.ru/osm/tools/overpass/api/interpreter",
}

// fetch downloads the roads into path. Downloads are kept in their own folder
// and only ever parsed as JSON.
func fetch(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	client := &http.Client{Timeout: 5 * time.Minute}
	var lastErr error
	for _, ep := range endpoints {
		req, err := http.NewRequest(http.MethodPost, ep, strings.NewReader(url.Values{"data": {query}}.Encode()))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("User-Agent", "flagdown-mapbuild/1.0 (one-off road extract)")
		resp, err := client.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		if resp.StatusCode != http.StatusOK {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
			resp.Body.Close()
			lastErr = fmt.Errorf("%s: %s: %s", ep, resp.Status, body)
			continue
		}
		tmp := path + ".part"
		f, err := os.Create(tmp)
		if err != nil {
			resp.Body.Close()
			return err
		}
		n, err := io.Copy(f, resp.Body)
		resp.Body.Close()
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			lastErr = err
			continue
		}
		fmt.Printf("fetched %.1f MB from %s\n", float64(n)/1e6, ep)
		return os.Rename(tmp, path)
	}
	return fmt.Errorf("every Overpass endpoint failed, last: %w", lastErr)
}
