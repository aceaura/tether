package shell

import (
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/korean"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"

	"github.com/aceaura/tether/internal/caps"
)

// DecodeOutput converts raw process output to UTF-8 (design §6.5).
// The powershell family forces UTF-8 via psPreamble, so valid UTF-8 is
// read as-is; if the preamble's encoding setter threw (redirected stdout
// without a console handle), output degrades to codepage transcoding.
// codepage 0 (Unix) means UTF-8 with the lossless fallback.
func DecodeOutput(b []byte, codepage int, family caps.Family) string {
	if family == caps.FamilyPowerShell && utf8.Valid(b) {
		return string(b)
	}
	if dec := decoderFor(codepage); dec != nil {
		if out, err := dec.Bytes(b); err == nil {
			return string(out)
		}
	}
	return fallbackDecode(b)
}

// decoderFor maps a Windows codepage to an x/text decoder (the 13-row
// table of design §6.5). 65001 (UTF-8) and unknown codepages return nil;
// the caller then uses fallbackDecode, which passes valid UTF-8 through
// unchanged.
func decoderFor(cp int) *encoding.Decoder {
	switch cp {
	case 65001: // UTF-8: pass through via fallbackDecode
		return nil
	case 936:
		return simplifiedchinese.GBK.NewDecoder()
	case 950:
		return traditionalchinese.Big5.NewDecoder()
	case 932:
		return japanese.ShiftJIS.NewDecoder()
	case 949:
		return korean.EUCKR.NewDecoder()
	case 437:
		return charmap.CodePage437.NewDecoder()
	case 850:
		return charmap.CodePage850.NewDecoder()
	case 852:
		return charmap.CodePage852.NewDecoder()
	case 866:
		return charmap.CodePage866.NewDecoder()
	case 1250:
		return charmap.Windows1250.NewDecoder()
	case 1251:
		return charmap.Windows1251.NewDecoder()
	case 1252:
		return charmap.Windows1252.NewDecoder()
	case 1253:
		return charmap.Windows1253.NewDecoder()
	case 1254:
		return charmap.Windows1254.NewDecoder()
	case 1255:
		return charmap.Windows1255.NewDecoder()
	case 1256:
		return charmap.Windows1256.NewDecoder()
	case 1257:
		return charmap.Windows1257.NewDecoder()
	case 1258:
		return charmap.Windows1258.NewDecoder()
	default:
		return nil
	}
}

// fallbackDecode returns valid UTF-8 unchanged; otherwise it maps every
// byte to the same-valued rune (latin1), preserving the original bytes
// losslessly instead of emitting U+FFFD replacement mojibake.
func fallbackDecode(b []byte) string {
	if utf8.Valid(b) {
		return string(b)
	}
	r := make([]rune, len(b))
	for i, c := range b {
		r[i] = rune(c)
	}
	return string(r)
}
