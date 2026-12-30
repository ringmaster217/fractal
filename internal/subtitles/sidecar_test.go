package subtitles

import (
	"net/netip"
	"testing"
)

func TestSidecarNames(t *testing.T) {
	const video = "Arrival (2016).mkv"
	for file, want := range map[string]sidecarName{
		"Arrival (2016).srt":                 {language: "und"},
		"arrival (2016).EN.srt":              {language: "en"},
		"Arrival (2016).eng.forced.srt":      {language: "en", forced: true},
		"Arrival (2016).en.hi.srt":           {language: "en", hearingImpaired: true},
		"Arrival (2016).hi.srt":              {language: "hi"},
		"Arrival (2016).French [SDH].ass":    {language: "fr", hearingImpaired: true},
		"Arrival (2016).pt-BR.default.vtt":   {language: "pt-BR", preset: true},
		"Arrival (2016) - Deutsch.srt":       {language: "de"},
		"Arrival (2016).commentary-2024.srt": {language: "und"},
	} {
		got, n, ok := matchSidecar(video, file)
		if !ok || n != len("Arrival (2016)") || got != want {
			t.Errorf("%s: %+v %d %v, want %+v", file, got, n, ok, want)
		}
	}
	for _, file := range []string{"Arrival.srt", "Arrival (2016)b.srt", "Other (2016).en.srt"} {
		if _, _, ok := matchSidecar(video, file); ok {
			t.Errorf("%s matched", file)
		}
	}
	for code, want := range map[string]string{"en": "English", "pt-BR": "Brazilian Portuguese", "und": "Unknown language"} {
		if got := label(code, false, false); got != want {
			t.Errorf("label of %s: %q", code, got)
		}
	}
	if got := label("ja", true, true); got != "Japanese (Forced)" {
		t.Errorf("forced: %q", got)
	}
}

func TestPublicAddresses(t *testing.T) {
	for address, want := range map[string]bool{
		"93.184.216.34": true, "2606:4700::1111": true,
		"127.0.0.1": false, "10.0.0.1": false, "172.16.9.1": false, "192.168.1.1": false, "169.254.169.254": false,
		"0.0.0.0": false, "0.1.2.3": false, "100.64.0.1": false, "224.0.0.1": false, "255.255.255.255": false,
		"::1": false, "::": false, "fe80::1": false, "fc00::1": false, "::ffff:127.0.0.1": false, "::ffff:10.1.1.1": false,
		"64:ff9b::7f00:1": false, "ff02::1": false, "2002:7f00:1::1": false, "2001:0:4136:e378::1": false,
	} {
		if got := Public(netip.MustParseAddr(address)); got != want {
			t.Errorf("%s: %v", address, got)
		}
	}
}
