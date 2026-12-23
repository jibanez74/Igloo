package helpers

import (
	"strings"
	"testing"

	"igloo/cmd/internal/must"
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
			name: "a tag that is not WebVTT's",
			raw:  "WEBVTT\n\n00:01.000 --> 00:02.000\nFirst <br> second x<y>z <cite>q</cite> <bold>\n",
			want: "WEBVTT\n\n00:01.000 --> 00:02.000\nFirst &lt;br> second x&lt;y>z &lt;cite>q&lt;/cite> &lt;bold>\n",
		},
		{
			name: "the encoder's own tags are kept",
			raw:  "WEBVTT\n\n00:01.000 --> 00:02.000\n<i>One</i> <b>two</b> <u>three</u>\n",
			want: "WEBVTT\n\n00:01.000 --> 00:02.000\n<i>One</i> <b>two</b> <u>three</u>\n",
		},
		{
			// Upstream's SubRip decoder passes these on as the text they were,
			// and the browser has always read them as markup.
			name: "WebVTT markup a SubRip file carried is kept",
			raw:  "WEBVTT\n\n00:01.000 --> 00:02.000\n<c.yellow.bg_blue>a b <b.loud>e <i.foo>g\n<00:00:03.280> hello<01:00:03.600> world <03.280>\n",
			want: "WEBVTT\n\n00:01.000 --> 00:02.000\n<c.yellow.bg_blue>a b <b.loud>e <i.foo>g\n<00:00:03.280> hello<01:00:03.600> world &lt;03.280>\n",
		},
		{
			name: "voice, language and ruby tags are kept",
			raw:  "WEBVTT\n\n00:01.000 --> 00:02.000\n<v Bob>hi</v> <lang en>x</lang> <ruby>k<rt>r</rt></ruby> <c>y</c>\n",
			want: "WEBVTT\n\n00:01.000 --> 00:02.000\n<v Bob>hi</v> <lang en>x</lang> <ruby>k<rt>r</rt></ruby> <c>y</c>\n",
		},
		{
			// A browser reads classes and an annotation up to the next ">",
			// wherever it is in the cue.
			name: "an annotation runs to the next > over a < and a line end",
			raw:  "WEBVTT\n\n00:01.000 --> 00:02.000\n<v.speaker Alice < Bob>hello <v Bob\nSmith>hi</v> <c.x <i>f</i> <v\nAnn>a <lang\r\nen>b\n",
			want: "WEBVTT\n\n00:01.000 --> 00:02.000\n<v.speaker Alice < Bob>hello <v Bob\nSmith>hi</v> <c.x <i>f</i> <v\nAnn>a <lang\r\nen>b\n",
		},
		{
			// A browser drops an end tag with more than its name in it as
			// one it does not know. Such a tag is far more often markup
			// written loosely than text meant to be seen, so it is left.
			name: "an end tag with more than a name in it is left",
			raw:  "WEBVTT\n\n00:01.000 --> 00:02.000\n<c.yellow>a</c.yellow> <i>b</i > <v Bob>c</v\n> <b>d</b>\n",
			want: "WEBVTT\n\n00:01.000 --> 00:02.000\n<c.yellow>a</c.yellow> <i>b</i > <v Bob>c</v\n> <b>d</b>\n",
		},
		{
			name: "a tag its cue never closes is text",
			raw:  "WEBVTT\n\n00:01.000 --> 00:02.000\n<i>a</i> <b c and <v Bob\nd e\n\n00:03.000 --> 00:04.000\nnext > cue\n",
			want: "WEBVTT\n\n00:01.000 --> 00:02.000\n<i>a</i> &lt;b c and &lt;v Bob\nd e\n\n00:03.000 --> 00:04.000\nnext > cue\n",
		},
		{
			name: "a timestamp no clock shows is text",
			raw:  "WEBVTT\n\n00:01.000 --> 00:02.000\n<00:99.999> a <00:59.999> b <61:00.000> c <0:01.000> d <000:01.000> e <1:60:00.000> f\n",
			want: "WEBVTT\n\n00:01.000 --> 00:02.000\n&lt;00:99.999> a <00:59.999> b &lt;61:00.000> c &lt;0:01.000> d &lt;000:01.000> e &lt;1:60:00.000> f\n",
		},
		{
			name: "hours of any length, and a form feed after a tag's name",
			raw:  "WEBVTT\n\n00:01.000 --> 00:02.000\n<0000000000000000000000000000000000001:02:03.004>a <7:00:00.000>b <v\fBob>c\n",
			want: "WEBVTT\n\n00:01.000 --> 00:02.000\n<0000000000000000000000000000000000001:02:03.004>a <7:00:00.000>b <v\fBob>c\n",
		},
		{
			// Chromium reads the timestamp and passes over the rest of the tag.
			name: "a timestamp with more after it in its tag",
			raw:  "WEBVTT\n\n00:01.000 --> 00:02.000\n<00:02.000 karaoke>a <1:00:02.000\nb>c <:02:03.004>d\n",
			want: "WEBVTT\n\n00:01.000 --> 00:02.000\n<00:02.000 karaoke>a <1:00:02.000\nb>c &lt;:02:03.004>d\n",
		},
		{
			name: "text with no line end after it",
			raw:  "WEBVTT\n\n00:01.000 --> 00:02.000\na < b <i>c</i>",
			want: "WEBVTT\n\n00:01.000 --> 00:02.000\na &lt; b <i>c</i>",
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
			name: "what Igloo's FFmpeg escaped is not escaped again",
			raw:  "WEBVTT\n\n00:01.000 --> 00:02.000\n<i>I &lt;3 you &gt;</i> &lt;c.yellow&gt; a --&gt; b\n",
			want: "WEBVTT\n\n00:01.000 --> 00:02.000\n<i>I &lt;3 you &gt;</i> &lt;c.yellow&gt; a --&gt; b\n",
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
			must.Eq(t, "escaped", string(got), tt.want)
			again := EscapeWebVTTText(got)
			must.Eq(t, "escaped twice", string(again), tt.want)
		})
	}
}

// A cue of one long line full of markup, or of "<" that is text, is read once:
// what is done at each "<" does not grow with the cue.
func BenchmarkEscapeWebVTTTextLongCue(b *testing.B) {
	for _, bracket := range []string{"<c.x>word</c> ", "< word ", "<v word "} {
		raw := []byte("WEBVTT\n\n00:01.000 --> 00:02.000\n" + strings.Repeat(bracket, 100_000) + "\n")
		b.Run(strings.TrimSpace(bracket), func(b *testing.B) {
			b.SetBytes(int64(len(raw)))
			for b.Loop() {
				EscapeWebVTTText(raw)
			}
		})
	}
}
