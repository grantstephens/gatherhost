package host

import (
	"bytes"
	"encoding/json"
	"log"
	"net/http"
	"time"
)

// The home site's analytics. Its pages name the same website and domain.
const (
	countedHome  = "whatsonlocal.org"
	umamiSend    = "https://a7s.hub13.xyz/api/send"
	umamiWebsite = "048919bb-f397-47bf-8719-90bd2cc9c907"
)

// Umami drops whatever doesn't look like a browser.
const umamiAgent = "Mozilla/5.0 (X11; Linux x86_64; rv:140.0) Gecko/20100101 Firefox/140.0"

var umamiClient = &http.Client{Timeout: 5 * time.Second}

// counter reports events that no page is around to see. Nothing about the
// visitor goes with them. Other home domains, as in tests, are not counted.
func counter(home string) func(string) {
	if home != countedHome {
		return func(string) {}
	}
	return func(event string) {
		go sendEvent(umamiSend, event)
	}
}

func sendEvent(endpoint, event string) {
	body, _ := json.Marshal(map[string]any{"type": "event", "payload": map[string]string{
		"website": umamiWebsite, "hostname": countedHome, "url": "/start/confirm", "name": event,
	}}) // strings can't fail
	req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		log.Printf("analytics: %v", err)
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", umamiAgent)
	res, err := umamiClient.Do(req)
	if err != nil {
		log.Printf("analytics: %v", err)
		return
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		log.Printf("analytics: %s: status %d", event, res.StatusCode)
	}
}
