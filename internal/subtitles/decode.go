package subtitles

import (
	"bytes"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/korean"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
	xunicode "golang.org/x/text/encoding/unicode"
	"golang.org/x/text/language"
)

// The names of the encodings a file may be found to be in, as
// SubtitleTrack.character_encoding reports them.
const (
	encodingUTF8    = "UTF-8"
	encodingUTF16LE = "UTF-16LE"
	encodingUTF16BE = "UTF-16BE"
)

// charsets are the legacy encodings, by name.
var charsets = map[string]encoding.Encoding{
	"GB18030":      simplifiedchinese.GB18030,
	"Big5":         traditionalchinese.Big5,
	"Shift_JIS":    japanese.ShiftJIS,
	"EUC-JP":       japanese.EUCJP,
	"EUC-KR":       korean.EUCKR,
	"windows-874":  charmap.Windows874,
	"windows-1250": charmap.Windows1250,
	"windows-1251": charmap.Windows1251,
	"windows-1252": charmap.Windows1252,
	"windows-1253": charmap.Windows1253,
	"windows-1254": charmap.Windows1254,
	"windows-1255": charmap.Windows1255,
	"windows-1256": charmap.Windows1256,
	"windows-1257": charmap.Windows1257,
	"ISO-8859-1":   charmap.ISO8859_1,
}

// byLanguage are the legacy encodings that files in a language are likely to
// be in, the likeliest first.
var byLanguage = map[string][]string{
	"zh": {"GB18030", "Big5"},
	"ja": {"Shift_JIS", "EUC-JP"},
	"ko": {"EUC-KR"},
	"th": {"windows-874"},
	"cs": {"windows-1250"}, "hr": {"windows-1250"}, "hu": {"windows-1250"}, "pl": {"windows-1250"},
	"ro": {"windows-1250"}, "sk": {"windows-1250"}, "sl": {"windows-1250"},
	"be": {"windows-1251"}, "bg": {"windows-1251"}, "mk": {"windows-1251"}, "ru": {"windows-1251"},
	"sr": {"windows-1251"}, "uk": {"windows-1251"},
	"el": {"windows-1253"},
	"tr": {"windows-1254"},
	"he": {"windows-1255"},
	"ar": {"windows-1256"}, "fa": {"windows-1256"}, "ur": {"windows-1256"},
	"et": {"windows-1257"}, "lt": {"windows-1257"}, "lv": {"windows-1257"},
}

// decode turns the bytes of a file into text and says what they were encoded
// as. lang is the BCP-47 tag of the text, if it is known: a legacy encoding
// cannot be told from the bytes alone.
func decode(data []byte, lang string) (text, name string, err error) {
	switch {
	case bytes.HasPrefix(data, []byte{0xEF, 0xBB, 0xBF}):
		data = data[3:]
		if !utf8.Valid(data) {
			return "", "", errNotText
		}
		return string(data), encodingUTF8, nil
	case bytes.HasPrefix(data, []byte{0xFF, 0xFE}):
		return utf16(data[2:], xunicode.LittleEndian, encodingUTF16LE)
	case bytes.HasPrefix(data, []byte{0xFE, 0xFF}):
		return utf16(data[2:], xunicode.BigEndian, encodingUTF16BE)
	}
	// Without a mark, UTF-16 shows by the empty half of its Latin characters.
	if even, odd := zeros(data); odd > len(data)/8 && even == 0 {
		return utf16(data, xunicode.LittleEndian, encodingUTF16LE)
	} else if even > len(data)/8 && odd == 0 {
		return utf16(data, xunicode.BigEndian, encodingUTF16BE)
	}
	if bytes.IndexByte(data, 0) >= 0 {
		return "", "", errNotText
	}
	if utf8.Valid(data) {
		return string(data), encodingUTF8, nil
	}
	tag, _ := language.Parse(lang)
	base, _ := tag.Base()
	candidates := byLanguage[base.String()]
	if script, _ := tag.Script(); base.String() == "zh" && script.String() == "Hant" {
		candidates = []string{"Big5", "GB18030"}
	}
	for _, name := range candidates {
		if text, ok := strict(data, charsets[name]); ok {
			return text, name, nil
		}
	}
	// With no language to go by: Chinese, which is common and gives itself
	// away by its commonest characters, or else Western European.
	if text, ok := strict(data, simplifiedchinese.GB18030); ok && chinese(text) {
		return text, "GB18030", nil
	}
	if text, ok := strict(data, charmap.Windows1252); ok {
		return text, "windows-1252", nil
	}
	// Latin-1 gives every byte a meaning.
	text, _ = strict(data, charmap.ISO8859_1)
	return text, "ISO-8859-1", nil
}

// reparse reads a file in the encoding it was found to be in before, which the
// track's language, changed since, might no longer lead to.
func reparse(data []byte, name string) (*File, error) {
	e, ok := charsets[name]
	if !ok {
		return Parse(data, "")
	}
	text, ok := strict(data, e)
	if !ok {
		return nil, errNotText
	}
	f, err := Parse([]byte(text), "")
	if err == nil {
		f.Encoding = name
	}
	return f, err
}

func utf16(data []byte, order xunicode.Endianness, name string) (string, string, error) {
	text, ok := strict(data, xunicode.UTF16(order, xunicode.IgnoreBOM))
	if !ok || len(data)%2 != 0 || strings.ContainsRune(text, 0) {
		return "", "", errNotText
	}
	return text, name, nil
}

// zeros counts the zero bytes at even and at odd places near the start.
func zeros(data []byte) (even, odd int) {
	for i, b := range data[:min(len(data), 4096)] {
		if b != 0 {
			continue
		}
		if i%2 == 0 {
			even++
		} else {
			odd++
		}
	}
	// As a share of the whole, of which only the start was looked at.
	if len(data) > 4096 {
		even, odd = even*len(data)/4096, odd*len(data)/4096
	}
	return even, odd
}

// strict decodes data, and fails where the decoder had to make something up.
func strict(data []byte, e encoding.Encoding) (string, bool) {
	out, err := e.NewDecoder().Bytes(data)
	if err != nil || bytes.ContainsRune(out, utf8.RuneError) {
		return "", false
	}
	return string(out), true
}

// commonest are the most frequent characters of written Chinese, in both
// forms.
const commonest = "的一是在不了有和人这中大为上个国我以要他时来用们生到作地于出就分对成会可主发年动同工也能下过子说产种面而方后多定行学法所民得經經這個國為們來時說對後還麼嗎吧呢啊你她它好没什么"

// chinese reports whether text reads as Chinese. Text in another encoding
// decoded as GB18030 is often all Han characters too, but rarely the common
// ones.
func chinese(text string) bool {
	han, common := 0, 0
	for _, r := range text {
		if unicode.Is(unicode.Han, r) {
			han++
			if strings.ContainsRune(commonest, r) {
				common++
			}
		}
	}
	return han > 0 && common*10 >= han
}
