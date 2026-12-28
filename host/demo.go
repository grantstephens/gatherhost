package host

import (
	"database/sql"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/pocketbase/pocketbase/core"
)

type demoPlace struct {
	name, address string
	lat, lon      float64
}

var demoPlaces = []demoPlace{
	{"Demo Village Hall", "1 High Street", 56.3969, -3.4374},
	{"The Demo Arms", "12 Mill Lane", 56.3952, -3.4308},
	{"Demo Riverside Park", "Riverside Walk", 56.3998, -3.4266},
	{"Demo Library", "3 Market Square", 56.3960, -3.4340},
}

// demoEvent repeats for ever, so a demo site always has something coming up.
type demoEvent struct {
	title, about, place, tag, cost string
	weekday                        time.Weekday
	// nth is which of the weekday in the month, -1 for the last, 0 for every week.
	nth          int
	hour, minute int
	length       time.Duration
}

var demoEvents = []demoEvent{
	{"Pub quiz", "Teams of up to six. Questions start sharp.", "The Demo Arms", "social", "£2 per person", time.Tuesday, 0, 20, 0, 2 * time.Hour},
	{"Knit and natter", "Bring your own project, or learn to start one.", "Demo Library", "crafts", "Free", time.Thursday, 0, 14, 0, 2 * time.Hour},
	{"Saturday morning run", "A friendly 5k. Walkers welcome.", "Demo Riverside Park", "sport", "Free", time.Saturday, 0, 9, 30, time.Hour},
	{"Farmers' market", "Local produce, baking and hot food.", "Demo Village Hall", "market", "Free entry", time.Saturday, 1, 10, 0, 4 * time.Hour},
	{"Community council meeting", "Open to all residents.", "Demo Village Hall", "community", "Free", time.Wednesday, 2, 19, 0, 90 * time.Minute},
	{"Sunday guided walk", "About five miles at an easy pace. Wear boots.", "Demo Riverside Park", "outdoors", "Free", time.Sunday, 0, 11, 0, 3 * time.Hour},
	{"Ceilidh", "Live band and a caller. No experience needed.", "Demo Village Hall", "music", "£10", time.Friday, -1, 19, 30, 4 * time.Hour},
}

var rruleDays = [...]string{"SU", "MO", "TU", "WE", "TH", "FR", "SA"}

func (d demoEvent) rule() string {
	day := rruleDays[d.weekday]
	if d.nth == 0 {
		return "FREQ=WEEKLY;BYDAY=" + day
	}
	return fmt.Sprintf("FREQ=MONTHLY;BYDAY=%d%s", d.nth, day)
}

func (d demoEvent) on(t time.Time) bool {
	switch {
	case t.Weekday() != d.weekday:
		return false
	case d.nth > 0:
		return (t.Day()-1)/7+1 == d.nth
	case d.nth < 0:
		return t.AddDate(0, 0, 7).Month() != t.Month()
	}
	return true
}

// firstStart is the next date the series falls on, after now.
func (d demoEvent) firstStart(now time.Time) time.Time {
	t := time.Date(now.Year(), now.Month(), now.Day(), d.hour, d.minute, 0, 0, now.Location())
	for !d.on(t) || !t.After(now) {
		t = t.AddDate(0, 0, 1)
	}
	return t
}

// seedDemo adds whichever demo events, places and tags the site is missing, so
// that deleted ones come back.
func seedDemo(app core.App, loc *time.Location) error {
	places := make(map[string]string, len(demoPlaces))
	for _, p := range demoPlaces {
		r, err := findOrCreate(app, "places", "name", p.name, map[string]any{
			"address": p.address, "latitude": p.lat, "longitude": p.lon,
			"city": "Demo Town", "country_code": "GB", "status": "approved",
		})
		if err != nil {
			return err
		}
		places[p.name] = r.Id
	}
	now := time.Now().In(loc)
	for _, d := range demoEvents {
		tag, err := findOrCreate(app, "tags", "name", d.tag, map[string]any{"status": "approved"})
		if err != nil {
			return err
		}
		start := d.firstStart(now)
		_, err = findOrCreate(app, "events", "title", d.title, map[string]any{
			"description":     "<p>" + d.about + "</p><p><em>A made-up event on a demonstration site.</em></p>",
			"start_datetime":  start.UTC(),
			"end_datetime":    start.Add(d.length).UTC(),
			"recurrence_rule": d.rule(),
			"place":           places[d.place],
			"tags":            []string{tag.Id},
			"cost":            d.cost,
			"status":          "published",
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// keepDemo seeds the site now and tops it up every night.
func keepDemo(app core.App, name string, loc *time.Location) error {
	if err := seedDemo(app, loc); err != nil {
		return err
	}
	return app.Cron().Add("demo-events", "30 4 * * *", func() {
		if err := seedDemo(app, loc); err != nil {
			log.Printf("%s: seed demo events: %v", name, err)
		}
	})
}

func findOrCreate(app core.App, collection, key, value string, fields map[string]any) (*core.Record, error) {
	r, err := app.FindFirstRecordByData(collection, key, value)
	if err == nil || !errors.Is(err, sql.ErrNoRows) {
		return r, err
	}
	col, err := app.FindCollectionByNameOrId(collection)
	if err != nil {
		return nil, err
	}
	r = core.NewRecord(col)
	r.Load(fields)
	r.Set(key, value)
	if err := app.Save(r); err != nil {
		return nil, fmt.Errorf("create demo %s %q: %w", collection, value, err)
	}
	return r, nil
}
