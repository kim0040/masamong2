package application

import "time"

// Discord is the attached gateway, nil until the daemon attaches one. Workers already running (resumed
// jobs, the scheduler) read it while the daemon attaches it, so it is held atomically.
func (s *Service) Discord() DiscordInfo {
	if d := s.discord.Load(); d != nil {
		return *d
	}
	return nil
}

// SetDiscord attaches the gateway; nil detaches it.
func (s *Service) SetDiscord(d DiscordInfo) {
	if d == nil {
		s.discord.Store(nil)
		return
	}
	s.discord.Store(&d)
}

// discordTold gathers what Discord says at once: a start brings one event for every server the bot is in, and a
// watcher that falls behind loses events.
const discordTold = 500 * time.Millisecond

// DiscordChanged tells who watches this service (the open console pages, the live doctor) that what they show of
// Discord is not what it was: the connection, the servers, their rooms or the bot's rights.
func (s *Service) DiscordChanged() {
	if s.discordTelling.Swap(true) {
		return
	}
	time.AfterFunc(discordTold, func() {
		s.discordTelling.Store(false) // before it is told: what changes from here on is told again
		s.emit("discord", "", nil)
	})
}
