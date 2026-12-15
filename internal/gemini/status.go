package gemini

import (
	"errors"
	"log"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/denis1011101/super_cm_bot/internal/agentbus"
)

// SetStatusBus makes the agent publish its own health and quota under selfName,
// so peer bots can learn that this one is out of budget without waiting for a
// Telegram message that may never be delivered.
func (a *Agent) SetStatusBus(reg *agentbus.Registry, selfName string) {
	a.busMu.Lock()
	defer a.busMu.Unlock()
	a.bus, a.selfName = reg, selfName
}

// StartStatusHeartbeat keeps the agent's status on the board current while no
// LLM call is happening. Every interval it re-stamps the last published state;
// if nothing was published yet it reports "ok, quota unknown". The returned
// function stops the heartbeat.
func (a *Agent) StartStatusHeartbeat(interval time.Duration) (stop func()) {
	if interval <= 0 {
		return func() {}
	}
	done := make(chan struct{})
	var once sync.Once
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				a.refreshStatus()
			}
		}
	}()
	a.refreshStatus()
	return func() { once.Do(func() { close(done) }) }
}

func (a *Agent) refreshStatus() {
	a.busMu.Lock()
	bus, self := a.bus, a.selfName
	a.busMu.Unlock()
	if bus == nil || self == "" {
		return
	}
	if !bus.Touch(self) {
		a.publishStatus(agentbus.HealthOK, agentbus.QuotaUnknown, agentbus.ErrNone, "started")
	}
}

// publishStatus is best effort: the board going wrong must never take the bot
// down with it, so failures are logged and swallowed.
func (a *Agent) publishStatus(health agentbus.Health, quota agentbus.Quota, errClass, detail string) {
	a.busMu.Lock()
	bus, self := a.bus, a.selfName
	a.busMu.Unlock()
	if bus == nil || self == "" {
		return
	}
	if _, err := bus.Report(self, health, quota, errClass, detail); err != nil {
		log.Printf("Agent.publishStatus: %v", err)
	}
}

// publishClassified reports a failure under its category, with no detail: the
// category is everything a peer needs, and any detail here would be built from
// an error string.
func (a *Agent) publishClassified(err error) {
	health, quota, class := classifyGeminiError(err)
	a.publishStatus(health, quota, class, "")
}

// classifyGeminiError turns a failure into the closed set peers understand.
// The error text itself is never forwarded: it can contain the request URL,
// which carries the API key.
func classifyGeminiError(err error) (agentbus.Health, agentbus.Quota, string) {
	if err == nil {
		return agentbus.HealthOK, agentbus.QuotaOK, agentbus.ErrNone
	}

	var apiErr *geminiAPIError
	if errors.As(err, &apiErr) {
		switch apiErr.StatusCode {
		case http.StatusTooManyRequests:
			return agentbus.HealthDegraded, agentbus.QuotaExhausted, agentbus.ErrResourceExausted
		case http.StatusInternalServerError, http.StatusBadGateway,
			http.StatusServiceUnavailable, http.StatusGatewayTimeout:
			return agentbus.HealthDegraded, agentbus.QuotaUnknown, agentbus.ErrUpstreamDown
		case http.StatusUnauthorized, http.StatusForbidden:
			return agentbus.HealthDown, agentbus.QuotaUnknown, agentbus.ErrConfig
		default:
			return agentbus.HealthDegraded, agentbus.QuotaUnknown, agentbus.ErrOther
		}
	}
	if isGeminiTimeout(err) {
		return agentbus.HealthDegraded, agentbus.QuotaUnknown, agentbus.ErrTimeout
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return agentbus.HealthDegraded, agentbus.QuotaUnknown, agentbus.ErrUpstreamDown
	}
	return agentbus.HealthDegraded, agentbus.QuotaUnknown, agentbus.ErrOther
}
