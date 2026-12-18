package helpers

import (
	"bytes"
	"testing"
)

func TestEscapeWebVTTText(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		raw  string
		want string
	}{
		{
			name: "text that reads as a tag",
			raw:  "WEBVTT\n\n00:01.000 --> 00:02.000\nI <3 you > everybody\n",
			want: "WEBVTT\n\n00:01.000 --> 00:02.000\nI &lt;3 you > everybody\n",
		},
		{
			name: "a comparison",
			raw:  "WEBVTT\n\n00:01.000 --> 00:02.000\n1 < 2 & 3 > 2\n",
			want: "WEBVTT\n\n00:01.000 --> 00:02.000\n1 &lt; 2 & 3 > 2\n",
		},
		{
			name: "a tag the encoder does not write",
			raw:  "WEBVTT\n\n00:01.000 --> 00:02.000\nFirst <br> second\n",
			want: "WEBVTT\n\n00:01.000 --> 00:02.000\nFirst &lt;br> second\n",
		},
		{
			name: "the encoder's own tags are kept",
			raw:  "WEBVTT\n\n00:01.000 --> 00:02.000\n<i>One</i> <b>two</b> <u>three</u>\n",
			want: "WEBVTT\n\n00:01.000 --> 00:02.000\n<i>One</i> <b>two</b> <u>three</u>\n",
		},
		{
			name: "markup beside literal text",
			raw:  "WEBVTT\n\n00:01.000 --> 00:02.000\n<i>a < b</i> and a<b\n",
			want: "WEBVTT\n\n00:01.000 --> 00:02.000\n<i>a &lt; b</i> and a&lt;b\n",
		},
		{
			name: "every line of a cue, and every cue",
			raw:  "WEBVTT\n\n00:01.000 --> 00:02.000\nfirst <1\nsecond <2\n\n00:03.000 --> 00:04.000\nthird <3\n",
			want: "WEBVTT\n\n00:01.000 --> 00:02.000\nfirst &lt;1\nsecond &lt;2\n\n00:03.000 --> 00:04.000\nthird &lt;3\n",
		},
		{
			name: "hours in the timing, cue settings and CRLF",
			raw:  "WEBVTT\r\n\r\n01:00:01.000 --> 01:00:02.000 line:0\r\na < b\r\n",
			want: "WEBVTT\r\n\r\n01:00:01.000 --> 01:00:02.000 line:0\r\na &lt; b\r\n",
		},
		{
			name: "a line of spaces does not end the cue",
			raw:  "WEBVTT\n\n00:01.000 --> 00:02.000\na\n \nb <c\n\u00a0\nd <e\n",
			want: "WEBVTT\n\n00:01.000 --> 00:02.000\na\n \nb &lt;c\n\u00a0\nd &lt;e\n",
		},
		{
			name: "only cue text is touched",
			raw:  "WEBVTT - <title>\n\nNOTE a < b\n\n00:01.000 --> 00:02.000\nplain\n",
			want: "WEBVTT - <title>\n\nNOTE a < b\n\n00:01.000 --> 00:02.000\nplain\n",
		},
		{
			name: "a character reference is left as the source wrote it",
			raw:  "WEBVTT\n\n00:01.000 --> 00:02.000\nTom &amp; Jerry &lt;3\n",
			want: "WEBVTT\n\n00:01.000 --> 00:02.000\nTom &amp; Jerry &lt;3\n",
		},
		{name: "nothing to escape", raw: "WEBVTT\n\n00:01.000 --> 00:02.000\nplain\n", want: "WEBVTT\n\n00:01.000 --> 00:02.000\nplain\n"},
		{name: "empty", raw: "", want: ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := EscapeWebVTTText([]byte(tt.raw))
			if string(got) != tt.want {
				t.Fatalf("EscapeWebVTTText(%q) =\n%q\nwant\n%q", tt.raw, got, tt.want)
			}
			again := EscapeWebVTTText(got)
			if !bytes.Equal(again, got) {
				t.Fatalf("escaping twice changed %q to %q", got, again)
			}
		})
	}
}
