package subtitles

import (
	"errors"
	"strings"
	"testing"
	"time"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/unicode"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

func encode(t *testing.T, e encoding.Encoding, text string) []byte {
	t.Helper()
	out, err := e.NewEncoder().Bytes([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func srt(line string) string {
	return "1\n00:00:01,000 --> 00:00:04,000\n" + line + "\n"
}

func TestEncodings(t *testing.T) {
	french := "Été à côté — « ça » coûte 5 €"
	chineseLine := "我们是在中国认识的。你好吗？"
	russian := "Привет, это мы. Что ты здесь делаешь?"
	utf16le := unicode.UTF16(unicode.LittleEndian, unicode.UseBOM)
	utf16be := unicode.UTF16(unicode.BigEndian, unicode.UseBOM)
	bare := unicode.UTF16(unicode.LittleEndian, unicode.IgnoreBOM)
	for name, c := range map[string]struct {
		data           []byte
		lang, encoding string
		text           string
	}{
		"UTF-8":              {[]byte(srt(french)), "", "UTF-8", french},
		"UTF-8 with mark":    {append([]byte{0xEF, 0xBB, 0xBF}, srt(french)...), "", "UTF-8", french},
		"CP1252":             {encode(t, charmap.Windows1252, srt(french)), "fr", "windows-1252", french},
		"CP1252 unnamed":     {encode(t, charmap.Windows1252, srt(french)), "", "windows-1252", french},
		"UTF-16LE":           {encode(t, utf16le, srt(chineseLine)), "", "UTF-16LE", chineseLine},
		"UTF-16BE":           {encode(t, utf16be, srt(french)), "", "UTF-16BE", french},
		"UTF-16 no mark":     {encode(t, bare, srt(french)), "", "UTF-16LE", french},
		"GB18030":            {encode(t, simplifiedchinese.GB18030, srt(chineseLine)), "zh", "GB18030", chineseLine},
		"GB18030 unnamed":    {encode(t, simplifiedchinese.GB18030, srt(chineseLine)), "", "GB18030", chineseLine},
		"Shift_JIS":          {encode(t, japanese.ShiftJIS, srt("こんにちは")), "ja", "Shift_JIS", "こんにちは"},
		"CP1251":             {encode(t, charmap.Windows1251, srt(russian)), "ru", "windows-1251", russian},
		"Latin-1 with holes": {[]byte(srt("a\x81b\xe9")), "en", "ISO-8859-1", "a\u0081bé"},
	} {
		got, err := Parse(c.data, c.lang)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if got.Encoding != c.encoding || len(got.Cues) != 1 || got.Cues[0].Text != c.text {
			t.Errorf("%s: %s %q, want %s %q", name, got.Encoding, got.Cues[0].Text, c.encoding, c.text)
		}
	}
	// Russian with no language is at least not taken for Chinese.
	if got, err := Parse(encode(t, charmap.Windows1251, srt(russian)), ""); err != nil || got.Encoding == "GB18030" {
		t.Errorf("unnamed Cyrillic: %+v %v", got, err)
	}
}

func cues(t *testing.T, data string) (*File, string) {
	t.Helper()
	got, err := Parse([]byte(data), "")
	if err != nil {
		t.Fatalf("%q: %v", data, err)
	}
	var out []string
	for _, c := range got.Cues {
		out = append(out, stamp(c.Start, ".")+">"+stamp(c.End, ".")+" "+strings.ReplaceAll(c.Text, "\n", "/"))
	}
	return got, strings.Join(out, "; ")
}

func TestFormats(t *testing.T) {
	for name, c := range map[string]struct {
		data   string
		format fractalv1.SubtitleTrack_Format
		want   string
	}{
		"SRT": {
			"\r\n1\r\n00:00:12,340 --> 00:00:15,120 X1:40\r\n<i>Hello</i>\r\n<font color=red>there</font>\r\n\r\n" +
				"after a blank\r\n\r\n2\r\n00:01:00,000 --> 00:01:01,000\r\n{\\an8}Top\r\n",
			fractalv1.SubtitleTrack_SRT,
			"00:00:12.340>00:00:15.120 <i>Hello</i>/there/after a blank; 00:01:00.000>00:01:01.000 Top",
		},
		"WebVTT": {
			"WEBVTT - a film\n\nNOTE\nnot a cue\n\nSTYLE\n::cue { color: red }\n\nintro\n00:12.340 --> 00:15.120 line:0\n<v Ann>Hi\n\n" +
				"00:00:01.000 --> 00:00:02.000\nEarlier\n",
			fractalv1.SubtitleTrack_WEBVTT,
			"00:00:01.000>00:00:02.000 Earlier; 00:00:12.340>00:00:15.120 <v Ann>Hi",
		},
		"ASS": {
			"[Script Info]\nScriptType: v4.00+\n\n[V4+ Styles]\nStyle: Default\n\n[Events]\n" +
				"Format: Layer, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text\n" +
				"Comment: 0,0:00:00.00,0:00:01.00,Default,,0,0,0,,nothing\n" +
				`Dialogue: 0,0:00:05.50,0:00:07.00,Default,,0,0,0,,{\pos(1,2)\i1}Well, well{\i0}\Nindeed\h!` + "\n" +
				`Dialogue: 0,0:00:01.00,0:00:02.00,Default,,0,0,0,,{\b1}Bold` + "\n" +
				`Dialogue: 0,0:00:08.00,0:00:09.00,Default,,0,0,0,,{\p1}m 0 0 l 1 1{\p0}` + "\n",
			fractalv1.SubtitleTrack_ASS,
			"00:00:01.000>00:00:02.000 <b>Bold</b>; 00:00:05.500>00:00:07.000 <i>Well, well</i>/indeed !",
		},
		"SSA": {
			"[Script Info]\nScriptType: v4.00\n\n[Events]\nFormat: Marked, Start, End, Text\nDialogue: Marked=0,0:00:01.00,0:00:02.00,Hi\n",
			fractalv1.SubtitleTrack_SSA,
			"00:00:01.000>00:00:02.000 Hi",
		},
		"TTML": {
			`<?xml version="1.0" encoding="utf-16"?>
<tt xmlns="http://www.w3.org/ns/ttml" xmlns:ttp="http://www.w3.org/ns/ttml#parameter" ttp:frameRate="25" ttp:tickRate="10">
 <body><div>
  <p begin="00:00:01.500" end="00:00:02:05">One<br/>
     <span>two</span> &amp; three</p>
  <p begin="30t" dur="500ms">Four</p>
  <p>untimed</p>
 </div></body>
</tt>`,
			fractalv1.SubtitleTrack_TTML,
			"00:00:01.500>00:00:02.200 One/two &amp; three; 00:00:03.000>00:00:03.500 Four",
		},
	} {
		got, text := cues(t, c.data)
		if got.Format != c.format || text != c.want {
			t.Errorf("%s: %s\n got %s\nwant %s", name, got.Format, text, c.want)
		}
	}
}

func TestBadFiles(t *testing.T) {
	for name, c := range map[string]struct {
		data        string
		line        int
		unsupported bool
	}{
		"bad SRT time":  {"1\n00:00:01,000 --> 00:00:02,000\nok\n\n2\n00:00:0x,000 --> 00:00:04,000\nno\n", 6, false},
		"ends first":    {"1\n00:00:05,000 --> 00:00:02,000\nno\n", 2, false},
		"text first":    {"Hello\n00:00:01,000 --> 00:00:02,000\nok\n", 1, false},
		"no cues":       {"WEBVTT\n\nNOTE nothing\n", 0, false},
		"bad VTT":       {"WEBVTT\n\nid\nnot a time\ntext\n", 4, false},
		"ASS no format": {"[Events]\nDialogue: 0,0:00:01.00,0:00:02.00,Hi\n", 2, false},
		"ASS bad time":  {"[Events]\nFormat: Start, End, Text\nDialogue: soon,0:00:02.00,Hi\n", 3, false},
		"TTML broken":   {"<tt>\n<body>\n<p begin=\"1s\" end=\"2s\">x</div>\n", 3, false},
		"TTML no end":   {"<tt><body><p begin=\"1s\">x</p></body></tt>", 1, false},
		"other XML":     {"<?xml version=\"1.0\"?>\n<html/>", 0, true},
		"empty":         {"\n\n", 0, true},
		"prose":         {"Once upon a time.\n", 0, true},
		"MicroDVD":      {"{1}{25}Hello\n", 0, true},
		"PGS":           {"PG\x00\x00\x00\x00", 0, true},
		"VobSub":        {"\x00\x00\x01\xba\x44", 0, true},
		"VobSub index":  {"# VobSub index file, v7\n", 0, true},
		"binary":        {"\x7fELF\x02\x01\x01\x00\x00\x00\x00\x03", 0, true},
	} {
		_, err := Parse([]byte(c.data), "")
		var bad *ParseError
		if !errors.As(err, &bad) || bad.Line != c.line || bad.Unsupported != c.unsupported {
			t.Errorf("%s: %v (%+v)", name, err, bad)
		}
	}
}

func TestWriting(t *testing.T) {
	list := []Cue{
		{Start: time.Second, End: 2 * time.Second, Text: "gone"},
		{Start: 9 * time.Second, End: 12 * time.Second, Text: "a < b & <i>c</i> <script> &amp; -->", Settings: "line:0"},
		{Start: time.Hour, End: time.Hour + time.Second, Text: "<v Ann>late</v>\n\nagain"},
	}
	moved := Timing{Offset: -10 * time.Second}
	want := "WEBVTT\n\n00:00:00.000 --> 00:00:02.000 line:0\na &lt; b &amp; <i>c</i> &lt;script&gt; &amp; --&gt;\n\n" +
		"00:59:50.000 --> 00:59:51.000\n<v Ann>late</v>\nagain\n"
	if got := string(WebVTT(list, moved)); got != want {
		t.Errorf("WebVTT:\n%q", got)
	}
	want = "1\n00:00:00,000 --> 00:00:02,000\na < b & <i>c</i> <script> & -->\n\n2\n00:59:50,000 --> 00:59:51,000\nlate\nagain\n"
	if got := string(SRT(list, moved)); got != want {
		t.Errorf("SRT:\n%q", got)
	}
	// 25 fps subtitles on a 23.976 fps picture drift apart from the anchor.
	drift := Timing{Rate: 25.0 / 23.976, Anchor: time.Minute, Offset: time.Second}
	if got := drift.At(time.Minute); got != 61*time.Second {
		t.Errorf("anchor: %v", got)
	}
	if got := drift.At(time.Minute + 23976*time.Millisecond); got != 86*time.Second {
		t.Errorf("drift: %v", got)
	}
	// Writing what was written reads back the same.
	again, err := Parse(WebVTT(list, Timing{}), "")
	if err != nil || len(again.Cues) != 3 || again.Cues[1].Settings != "line:0" {
		t.Errorf("round trip: %+v %v", again, err)
	}
}
