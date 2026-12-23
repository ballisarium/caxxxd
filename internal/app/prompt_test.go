package app_test

import (
	"testing"

	"github.com/ballisarium/caxxxd/internal/app"
)

// pastingPrompter answers the opening menu by pasting, for as long as it has
// something to paste, and follows its script everywhere else.
type pastingPrompter struct {
	*scriptPrompter
	pastes []string
}

func (p *pastingPrompter) ChooseOrPaste(question string, choices []app.Choice, initial int) (int, string, error) {
	if len(p.pastes) > 0 {
		pasted := p.pastes[0]
		p.pastes = p.pastes[1:]
		return 0, pasted, nil
	}
	picked, err := p.Choose(question, choices, initial)
	return picked, "", err
}

func TestALinkPastedIntoTheOpeningMenuIsLookedUpAtOnce(t *testing.T) {
	prompter := &pastingPrompter{scriptPrompter: script(pick("Video")), pastes: []string{"not a link", link + "\n" + link, link + " " + link, link}}
	session := newSession(t, prompter.scriptPrompter, func(o *app.Options) { o.Prompter = prompter }).run()

	session.requireScripted()
	if len(prompter.pastes) != 0 {
		t.Fatalf("a paste that is not one link was accepted, leaving %q", prompter.pastes)
	}
	session.requireDrawn("That is not a link caxxxd can open", "Example Video")
	session.requireNotAsked("Paste a media URL")
	session.requireAsked("Video quality")
}
