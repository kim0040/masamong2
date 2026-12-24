package application

import "time"

// DiscordOutage is a time the bot was not connected to Discord.
type DiscordOutage struct {
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
}

const (
	// outageLong is how long the bot has to be away for it to be worth a word: Discord moves a connection every few
	// hours, and a router that restarts takes a minute or two.
	outageLong  = 5 * time.Minute
	outagesKept = 20
	outagesKey  = "discord:outages"
)

// NoteDiscordOutage writes down that the bot was not connected to Discord from from until to, and has the operators
// told, now that a message can reach them. The gateway calls it once the connection holds again.
func (s *Service) NoteDiscordOutage(from, to time.Time) {
	if s.Store == nil || to.Sub(from) <= outageLong {
		return
	}
	o := DiscordOutage{From: from.UTC().Truncate(time.Second), To: to.UTC().Truncate(time.Second)}
	err := kvUpdate(s, outagesKey, func(noted []DiscordOutage) []DiscordOutage {
		noted = append(noted, o)
		return noted[max(len(noted)-outagesKept, 0):]
	})
	if err != nil {
		s.Log.Warn("discord outage not written down", "err", err)
	}
	s.Log.Info("discord connection is back after a long outage", "from", o.From.Format(time.RFC3339), "lasted", o.To.Sub(o.From).String())
	s.queueAlert(alertOutage, map[string]any{"from": s.clockTime(from), "to": s.clockTime(to)})
}

// lastDiscordOutage is the newest long outage for the console, or nil.
func (s *Service) lastDiscordOutage() *DiscordOutage {
	var noted []DiscordOutage
	if ok, err := s.kvGet(outagesKey, &noted); !ok || err != nil || len(noted) == 0 {
		return nil
	}
	return &noted[len(noted)-1]
}
