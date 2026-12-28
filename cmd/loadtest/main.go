// Command loadtest seeds sites for gatherhost and measures the server under load.
//
//	loadtest -seed -data DIR -sites FILE     write the sites
//	loadtest -sites FILE -pid PID            hit a running gatherhost
//
// Seeded sites are copies of one template, so they share secrets. That is fine
// for measuring and must never be how real sites are created.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing/fstest"
	"time"

	"github.com/pocketbase/pocketbase/core"

	"github.com/grantstephens/gather/instance"

	"gatherhost/host"
)

func main() {
	var (
		seed      = flag.Bool("seed", false, "create the sites instead of hitting them")
		dataDir   = flag.String("data", "data", "data directory to seed")
		sitesFile = flag.String("sites", "sites.json", "sites file")
		count     = flag.Int("count", 100, "sites to seed")
		events    = flag.Int("events", 300, "events per site")
		addr      = flag.String("addr", "127.0.0.1:8090", "gatherhost address")
		pid       = flag.Int("pid", 0, "gatherhost process, for memory readings")
		duration  = flag.Duration("duration", 30*time.Second, "how long to hit")
		workers   = flag.Int("workers", 50, "concurrent requests")
	)
	flag.Parse()

	var err error
	if *seed {
		err = seedSites(*dataDir, *sitesFile, *count, *events)
	} else {
		err = hit(*sitesFile, *addr, *pid, *workers, *duration)
	}
	if err != nil {
		log.Fatal(err)
	}
}

func seedSites(dataDir, sitesFile string, count, events int) error {
	template := filepath.Join(dataDir, "template")
	i, err := instance.Open(template, instance.Config{
		BaseURL:  "http://template.localhost",
		Location: time.UTC,
		Frontend: fstest.MapFS{},
	})
	if err != nil {
		return err
	}
	if err := fill(i.App, events); err != nil {
		return err
	}
	// Let the hooks' background saves finish before the databases close.
	time.Sleep(2 * time.Second)
	if err := i.Close(); err != nil {
		return err
	}

	sites := make([]host.Site, count)
	for n := range sites {
		sites[n] = host.Site{Host: fmt.Sprintf("s%d.localhost", n), Timezone: "Europe/London"}
		if err := os.CopyFS(filepath.Join(dataDir, sites[n].Host), os.DirFS(template)); err != nil {
			return err
		}
	}
	raw, err := json.Marshal(sites)
	if err != nil {
		return err
	}
	return os.WriteFile(sitesFile, raw, 0o644)
}

func fill(app core.App, events int) error {
	return app.RunInTransaction(func(tx core.App) error {
		add := func(collection string, fields map[string]any) (string, error) {
			col, err := tx.FindCachedCollectionByNameOrId(collection)
			if err != nil {
				return "", err
			}
			r := core.NewRecord(col)
			r.Load(fields)
			return r.Id, tx.Save(r)
		}
		var places, tags []string
		for n := range 30 {
			id, err := add("places", map[string]any{"name": fmt.Sprintf("Village Hall %d", n), "city": "Perth", "status": "approved"})
			if err != nil {
				return fmt.Errorf("place: %w", err)
			}
			places = append(places, id)
		}
		for n := range 10 {
			id, err := add("tags", map[string]any{"name": fmt.Sprintf("tag%d", n), "status": "approved", "color": "#336699"})
			if err != nil {
				return fmt.Errorf("tag: %w", err)
			}
			tags = append(tags, id)
		}
		start := time.Now().UTC().Truncate(time.Hour)
		description := strings.Repeat("A friendly community evening with music and food. ", 8)
		for n := range events {
			rule := ""
			if n%10 == 0 {
				rule = "FREQ=WEEKLY"
			}
			_, err := add("events", map[string]any{
				"title":           fmt.Sprintf("Event %d", n),
				"description":     description,
				"start_datetime":  start.Add(time.Duration(n) * 7 * time.Hour),
				"status":          "published",
				"place":           places[n%len(places)],
				"tags":            []string{tags[n%len(tags)]},
				"recurrence_rule": rule,
			})
			if err != nil {
				return fmt.Errorf("event: %w", err)
			}
		}
		return nil
	})
}

// memory returns the process's current and peak resident size in MB.
func memory(pid int) (now, peak int) {
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	if err != nil {
		return 0, 0
	}
	for _, line := range strings.Split(string(raw), "\n") {
		var kb int
		if _, err := fmt.Sscanf(line, "VmRSS: %d kB", &kb); err == nil {
			now = kb / 1024
		}
		if _, err := fmt.Sscanf(line, "VmHWM: %d kB", &kb); err == nil {
			peak = kb / 1024
		}
	}
	return now, peak
}

func hit(sitesFile, addr string, pid, workers int, duration time.Duration) error {
	raw, err := os.ReadFile(sitesFile)
	if err != nil {
		return err
	}
	var sites []host.Site
	if err := json.Unmarshal(raw, &sites); err != nil {
		return err
	}
	paths := []struct{ path, agent string }{
		{"/api/events/expanded", "Mozilla"},
		{"/", "Mozilla"},
		{"/", "Googlebot"},
		{"/api/collections/events/records?expand=place,tags&sort=start_datetime", "Mozilla"},
		{"/feed.ics", "Mozilla"},
		{"/sitemap.xml", "Googlebot"},
	}
	before, _ := memory(pid)

	var (
		mu       sync.Mutex
		times    = make([][]time.Duration, len(paths))
		failures = map[string]int{}
		wg       sync.WaitGroup
	)
	client := &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{MaxIdleConnsPerHost: workers}}
	deadline := time.Now().Add(duration)
	for range workers {
		wg.Go(func() {
			for time.Now().Before(deadline) {
				p := rand.IntN(len(paths))
				req, _ := http.NewRequest(http.MethodGet, "http://"+addr+paths[p].path, nil)
				req.Host = sites[rand.IntN(len(sites))].Host
				req.Header.Set("User-Agent", paths[p].agent)
				start := time.Now()
				res, err := client.Do(req)
				failure := ""
				if err != nil {
					failure = err.Error()
				} else {
					_, _ = io.Copy(io.Discard, res.Body)
					_ = res.Body.Close()
					if res.StatusCode != http.StatusOK {
						failure = fmt.Sprintf("%s: %d", paths[p].path, res.StatusCode)
					}
				}
				mu.Lock()
				if failure != "" {
					failures[failure]++
				} else {
					times[p] = append(times[p], time.Since(start))
				}
				mu.Unlock()
			}
		})
	}
	wg.Wait()

	after, peak := memory(pid)
	total := 0
	for p, t := range times {
		if len(t) == 0 {
			continue
		}
		total += len(t)
		slices.Sort(t)
		fmt.Printf("%-75s %-9s n=%-6d p50=%-8s p99=%s\n", paths[p].path, paths[p].agent, len(t),
			t[len(t)/2].Round(100*time.Microsecond), t[len(t)*99/100].Round(100*time.Microsecond))
	}
	fmt.Printf("sites=%d workers=%d ok=%d rps=%.0f rss before=%dMB after=%dMB peak=%dMB\n",
		len(sites), workers, total, float64(total)/duration.Seconds(), before, after, peak)
	for f, n := range failures {
		fmt.Printf("failed %d times: %s\n", n, f)
	}
	return nil
}
