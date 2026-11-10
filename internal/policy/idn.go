package policy

import "strings"

// Domain names reach the proxy in two spellings: browsers send the ASCII
// ("xn--") form on the wire, while a parent may type the Unicode form into a
// block list. Both are reduced to the ASCII form before any comparison, so a
// blocked IDN domain cannot be reached through its other spelling. This is
// the Punycode encoding of RFC 3492; it does not apply Unicode normalization.

const (
	pcBase        = 36
	pcTMin        = 1
	pcTMax        = 26
	pcSkew        = 38
	pcDamp        = 700
	pcInitialBias = 72
	pcInitialN    = 128
)

// dotMapper turns the dot look-alikes browsers also treat as label
// separators (ideographic full stop and friends) into a plain dot.
var dotMapper = strings.NewReplacer("\u3002", ".", "\uff0e", ".", "\uff61", ".")

// toASCIIHost converts every non-ASCII label of an already lowercased host to
// its "xn--" form. Hosts that are plain ASCII are returned untouched.
func toASCIIHost(host string) string {
	ascii := true
	for _, r := range host {
		if r >= 0x80 {
			ascii = false
			break
		}
	}
	if ascii {
		return host
	}
	labels := strings.Split(dotMapper.Replace(host), ".")
	for i, l := range labels {
		if enc, ok := punycodeLabel(l); ok {
			labels[i] = enc
		}
	}
	return strings.Join(labels, ".")
}

func punycodeLabel(label string) (string, bool) {
	hasNonASCII := false
	for _, r := range label {
		if r >= 0x80 {
			hasNonASCII = true
			break
		}
	}
	if !hasNonASCII {
		return label, true
	}
	out, ok := punycodeEncode([]rune(label))
	if !ok {
		return "", false
	}
	return "xn--" + out, true
}

func punycodeAdapt(delta, numPoints int, first bool) int {
	if first {
		delta /= pcDamp
	} else {
		delta /= 2
	}
	delta += delta / numPoints
	k := 0
	for delta > ((pcBase-pcTMin)*pcTMax)/2 {
		delta /= pcBase - pcTMin
		k += pcBase
	}
	return k + (pcBase-pcTMin+1)*delta/(delta+pcSkew)
}

func punycodeDigit(d int) byte {
	if d < 26 {
		return byte('a' + d)
	}
	return byte('0' + d - 26)
}

func punycodeEncode(in []rune) (string, bool) {
	var out []byte
	for _, r := range in {
		if r < 0x80 {
			out = append(out, byte(r))
		}
	}
	basic := len(out)
	handled := basic
	if basic > 0 {
		out = append(out, '-')
	}
	n, delta, bias := pcInitialN, 0, pcInitialBias
	for handled < len(in) {
		m := int(^uint32(0) >> 1)
		for _, r := range in {
			if int(r) >= n && int(r) < m {
				m = int(r)
			}
		}
		if (m - n) > (int(^uint32(0)>>1)-delta)/(handled+1) {
			return "", false
		}
		delta += (m - n) * (handled + 1)
		n = m
		for _, r := range in {
			if int(r) < n {
				delta++
			}
			if int(r) != n {
				continue
			}
			q := delta
			for k := pcBase; ; k += pcBase {
				t := k - bias
				if t < pcTMin {
					t = pcTMin
				} else if t > pcTMax {
					t = pcTMax
				}
				if q < t {
					break
				}
				out = append(out, punycodeDigit(t+(q-t)%(pcBase-t)))
				q = (q - t) / (pcBase - t)
			}
			out = append(out, punycodeDigit(q))
			bias = punycodeAdapt(delta, handled+1, handled == basic)
			delta = 0
			handled++
		}
		delta++
		n++
	}
	return string(out), true
}
