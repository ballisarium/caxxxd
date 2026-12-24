package app

import (
	"slices"
	"testing"
)

func TestLinksAreFoundInWhatWasPasted(t *testing.T) {
	const link = "https://example.test/item?v=a&t=90"
	tests := []struct {
		text string
		want []string
	}{
		{link, []string{link}},
		{"  " + link + "\n", []string{link}},
		{"\u200b" + link + "\u00a0", []string{link}},
		{`"` + link + `"`, []string{link}},
		{"<" + link + ">", []string{link}},
		{"[a video](" + link + ")", []string{link}},
		{"Watch this: " + link + ", it is good", []string{link}},
		{"https://example.test/wiki/File:A_(film).webm", []string{"https://example.test/wiki/File:A_(film).webm"}},
		{"HTTPS://Example.test/x", []string{"HTTPS://Example.test/x"}},
		{"youtube.com/watch?v=a", []string{"https://youtube.com/watch?v=a"}},
		{"//example.test/x", []string{"https://example.test/x"}},
		{"https://пример.рф/видео", []string{"https://пример.рф/видео"}},
		{link + "\n" + link + "&b=2\n" + link, []string{link, link + "&b=2"}},
		{"youtu.be/a\nhttps://b.test/1, vimeo.com/2", []string{"https://youtu.be/a", "https://b.test/1", "https://vimeo.com/2"}},
		{"I like " + link + ". And you?", []string{link}},
		{"'" + link + "'", []string{link}},
		{link + link + "&b=2", []string{link, link + "&b=2"}},
		{"https://web.archive.test/web/2020/https://example.test/x", []string{"https://web.archive.test/web/2020/https://example.test/x"}},
		{"never gonna give you up", nil},
		{"~/Movies/film.mp4", nil},
		{"someone@example.test", nil},
		{"", nil},
	}
	for _, test := range tests {
		if got := linksIn(test.text); !slices.Equal(got, test.want) {
			t.Errorf("linksIn(%q) = %q, want %q", test.text, got, test.want)
		}
	}
}
