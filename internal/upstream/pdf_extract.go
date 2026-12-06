package upstream

import (
	"bytes"
	"compress/zlib"
	"encoding/hex"
	"io"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

// extractPDFText performs bounded, zero-dependency text extraction from PDF
// content streams (plain or FlateDecode). Scanned PDFs or PDFs with opaque
// custom font encodings return readable=false instead of garbled output.
func extractPDFText(data []byte) (text string, readable bool) {
	defer func() {
		if recover() != nil {
			text, readable = "", false
		}
	}()
	if !bytes.HasPrefix(data, []byte("%PDF")) {
		return "", false
	}
	budget := int64(maxUnzippedXMLBytes)
	var out strings.Builder
	pos := 0
	for pos < len(data) && budget > 0 {
		idx := bytes.Index(data[pos:], []byte("stream"))
		if idx < 0 {
			break
		}
		streamStart := pos + idx + len("stream")
		if streamStart < len(data) && data[streamStart] == '\r' {
			streamStart++
		}
		if streamStart < len(data) && data[streamStart] == '\n' {
			streamStart++
		}
		endIdx := bytes.Index(data[streamStart:], []byte("endstream"))
		if endIdx < 0 {
			break
		}
		rawStream := bytes.TrimRight(data[streamStart:streamStart+endIdx], "\r\n")
		pos = streamStart + endIdx + len("endstream")

		decoded := rawStream
		if zr, err := zlib.NewReader(bytes.NewReader(rawStream)); err == nil {
			b, readErr := io.ReadAll(io.LimitReader(zr, budget+1))
			zr.Close()
			if readErr == nil && int64(len(b)) <= budget {
				decoded = b
				budget -= int64(len(b))
			} else {
				continue
			}
		} else {
			if int64(len(rawStream)) > budget {
				continue
			}
			budget -= int64(len(rawStream))
		}

		if bytes.Contains(decoded, []byte("BT")) && (bytes.Contains(decoded, []byte("Tj")) || bytes.Contains(decoded, []byte("TJ"))) {
			chunk := extractPDFTextOperators(decoded)
			if chunk != "" {
				if out.Len() > 0 {
					out.WriteByte('\n')
				}
				out.WriteString(chunk)
			}
		}
	}

	result := strings.TrimSpace(out.String())
	if !looksReadablePDFText(result) {
		return "", false
	}
	return result, true
}

func extractPDFTextOperators(stream []byte) string {
	var out strings.Builder
	i := 0
	n := len(stream)
	inBT := false
	for i < n {
		if !inBT {
			idx := bytes.Index(stream[i:], []byte("BT"))
			if idx < 0 {
				break
			}
			i += idx + 2
			inBT = true
			continue
		}
		if i+2 <= n && stream[i] == 'E' && stream[i+1] == 'T' && (i+2 == n || isPDFDelim(stream[i+2])) {
			inBT = false
			if out.Len() > 0 && !strings.HasSuffix(out.String(), "\n") {
				out.WriteByte('\n')
			}
			i += 2
			continue
		}
		switch stream[i] {
		case '(':
			s, next := readPDFLiteralString(stream, i)
			if s != "" {
				out.WriteString(s)
			}
			i = next
		case '<':
			if i+1 < n && stream[i+1] == '<' {
				i += 2
				continue
			}
			s, next := readPDFHexString(stream, i)
			if s != "" {
				out.WriteString(s)
			}
			i = next
		case 'T':
			if i+1 < n && (stream[i+1] == 'd' || stream[i+1] == 'D' || stream[i+1] == '*') {
				if out.Len() > 0 && !strings.HasSuffix(out.String(), "\n") {
					out.WriteByte('\n')
				}
				i += 2
				continue
			}
			i++
		default:
			i++
		}
	}
	return strings.TrimSpace(out.String())
}

func isPDFDelim(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r' || b == '\n' || b == '(' || b == ')' || b == '<' || b == '>' || b == '[' || b == ']' || b == '/'
}

func readPDFLiteralString(b []byte, start int) (string, int) {
	var buf []byte
	depth := 0
	i := start
	for i < len(b) {
		ch := b[i]
		if ch == '\\' && i+1 < len(b) {
			next := b[i+1]
			switch next {
			case 'n':
				buf = append(buf, '\n')
			case 'r':
				buf = append(buf, '\r')
			case 't':
				buf = append(buf, '\t')
			case '(', ')', '\\':
				buf = append(buf, next)
			default:
				if next >= '0' && next <= '7' {
					val := int(next - '0')
					consumed := 2
					for k := 0; k < 2 && i+consumed < len(b) && b[i+consumed] >= '0' && b[i+consumed] <= '7'; k++ {
						val = val*8 + int(b[i+consumed]-'0')
						consumed++
					}
					buf = append(buf, byte(val&0xff))
					i += consumed
					continue
				}
				buf = append(buf, next)
			}
			i += 2
			continue
		}
		if ch == '(' {
			depth++
			if depth > 1 {
				buf = append(buf, ch)
			}
			i++
			continue
		}
		if ch == ')' {
			depth--
			i++
			if depth <= 0 {
				break
			}
			buf = append(buf, ch)
			continue
		}
		buf = append(buf, ch)
		i++
	}
	return decodePDFBytes(buf), i
}

func readPDFHexString(b []byte, start int) (string, int) {
	end := bytes.IndexByte(b[start+1:], '>')
	if end < 0 {
		return "", len(b)
	}
	rawHex := strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, string(b[start+1:start+1+end]))
	if len(rawHex)%2 == 1 {
		rawHex += "0"
	}
	decoded, err := hex.DecodeString(rawHex)
	if err != nil {
		return "", start + 1 + end + 1
	}
	return decodePDFBytes(decoded), start + 1 + end + 1
}

func decodePDFBytes(b []byte) string {
	if len(b) >= 2 && b[0] == 0xfe && b[1] == 0xff {
		pairs := make([]uint16, 0, (len(b)-2)/2)
		for i := 2; i+1 < len(b); i += 2 {
			pairs = append(pairs, uint16(b[i])<<8|uint16(b[i+1]))
		}
		return cleanPlainText(string(utf16.Decode(pairs)))
	}
	if utf8.Valid(b) {
		return cleanPlainText(string(b))
	}
	return ""
}

func looksReadablePDFText(s string) bool {
	if len([]rune(s)) < 6 {
		return false
	}
	printable, total := 0, 0
	for _, r := range s {
		if unicode.IsSpace(r) {
			continue
		}
		total++
		if unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsPunct(r) || unicode.Is(unicode.Han, r) {
			printable++
		}
	}
	return total >= 6 && printable*10 >= total*7
}
