package action

import "time"

// Card is how a personal or subscription feature (consent, fortune, notices) wants its result shown in
// chat: already localized by the Application, so the Discord connector renders it without knowing the
// feature. It travels in Result.Output["card"] and is plain JSON for the console and CLI too.
type Card struct {
	Title     string       `json:"title,omitempty"`
	Text      string       `json:"text,omitempty"`
	Tone      string       `json:"tone,omitempty"` // ok (default) | warn | error | neutral | fortune | school | transfer | reminder | quake
	Fields    []CardField  `json:"fields,omitempty"`
	Buttons   []CardButton `json:"buttons,omitempty"`
	Footer    string       `json:"footer,omitempty"`
	URL       string       `json:"url,omitempty"`
	ImageURL  string       `json:"image_url,omitempty"`
	ImageAlt  string       `json:"-"`                   // what a screen reader says for the generated picture sent with the card or in its place
	Timestamp string       `json:"timestamp,omitempty"` // RFC 3339; shown by the footer in the reader's time zone
	Ephemeral bool         `json:"ephemeral,omitempty"` // only the person who asked sees it (slash commands)
	Pressed   string       `json:"-"`                   // what a button's answer does to the card the button is on: CardNext, CardDone, or nothing

	Moments map[string]time.Time `json:"-"` // the times that Text and the field values name (At)
}

// At names a moment in Text or in a field's value by these words. Discord shows it there in each reader's own time zone,
// with how far off it is; everything else that reads the card has the words.
func (c *Card) At(words string, at time.Time) string {
	if c.Moments == nil {
		c.Moments = map[string]time.Time{}
	}
	c.Moments[words] = at
	return words
}

// Card.Pressed: the card with the button turns into this one (CardNext), or it is over (CardDone): what one person
// sees turns into this card, and what a room sees keeps its text under this title and loses its buttons.
const (
	CardNext = "next"
	CardDone = "done"
)

// CardField is a labelled value.
type CardField struct {
	Name   string `json:"name"`
	Value  string `json:"value"`
	Inline bool   `json:"inline,omitempty"`
}

// CardButton is a button whose press comes back as a component interaction with ID as its custom ID
// ("<feature>:<verb>:<args>"); the connector maps it to an Action. A URL button just opens the link.
type CardButton struct {
	ID    string `json:"id,omitempty"`
	Label string `json:"label"`
	Style string `json:"style,omitempty"` // primary | secondary | success | danger | link
	URL   string `json:"url,omitempty"`
}

// WithCard attaches a card to an OK result's output.
func WithCard(res Result, c Card) Result {
	if res.Output == nil {
		res.Output = map[string]any{}
	}
	res.Output["card"] = c
	return res
}
