package host

import (
	"encoding/json"
	"testing"
	"testing/fstest"
	"time"
)

func TestDemoSiteAlwaysHasUpcomingEvents(t *testing.T) {
	h, err := Open([]Site{{Host: london, Timezone: "Europe/London", Demo: true}}, Options{
		DataDir:   t.TempDir(),
		PublicURL: func(host string) string { return "https://" + host },
		Frontend:  fstest.MapFS{"index.html": {Data: []byte("<title>Gather</title>")}},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })
	site, _ := h.Site(london)

	upcoming := func() map[string]int {
		t.Helper()
		var res struct {
			Items []struct {
				Title string `json:"title"`
			} `json:"items"`
		}
		if err := json.Unmarshal([]byte(get(t, h, london, "/api/events/upcoming")), &res); err != nil {
			t.Fatal(err)
		}
		titles := map[string]int{}
		for _, e := range res.Items {
			titles[e.Title]++
		}
		return titles
	}
	check := func() {
		t.Helper()
		got := upcoming()
		for _, d := range demoEvents {
			if got[d.title] != 1 {
				t.Errorf("%q listed %d times in %v", d.title, got[d.title], got)
			}
		}
	}
	check()

	// What the daily job does: restore what was deleted, without duplicates.
	quiz, err := site.App.FindFirstRecordByData("events", "title", "Pub quiz")
	if err != nil {
		t.Fatal(err)
	}
	if err := site.App.Delete(quiz); err != nil {
		t.Fatal(err)
	}
	loc, _ := time.LoadLocation("Europe/London")
	if err := seedDemo(site.App, loc); err != nil {
		t.Fatal(err)
	}
	check()
	if n, err := site.App.CountRecords("events"); err != nil || n != int64(len(demoEvents)) {
		t.Errorf("%d events (%v), want %d", n, err, len(demoEvents))
	}
}

func TestDemoFirstStart(t *testing.T) {
	loc, _ := time.LoadLocation("Europe/London")
	now := time.Date(2026, 12, 25, 20, 0, 0, 0, loc) // the last Friday, after the ceilidh began
	for _, c := range []struct {
		event demoEvent
		want  string
	}{
		{demoEvent{weekday: time.Friday, nth: -1, hour: 19, minute: 30}, "2027-01-29 19:30"},
		{demoEvent{weekday: time.Saturday, nth: 1, hour: 10}, "2027-01-02 10:00"},
		{demoEvent{weekday: time.Wednesday, nth: 2, hour: 19}, "2027-01-13 19:00"},
		{demoEvent{weekday: time.Friday, hour: 21}, "2026-12-25 21:00"},
	} {
		if got := c.event.firstStart(now).Format("2006-01-02 15:04"); got != c.want {
			t.Errorf("%s: got %s, want %s", c.event.rule(), got, c.want)
		}
	}
}
