package trie

import "strings"

// NewOpenBoxDomainSetBuilder reserves both the root and wildcard keys for
// inclusive suffixes. Build and lookup still use the upstream DomainSet.
func NewOpenBoxDomainSetBuilder(maxKeys int) DomainSetBuilder {
	return DomainSetBuilder{keys: make([]string, 0, maxKeys)}
}

// InsertOpenBoxDNS avoids splitting, joining and reversing the same plain DNS
// name twice. The root and ".+" keys share a backing string. Fall through to
// Insert for unusual labels so the upstream validation rules stay in force.
func (b *DomainSetBuilder) InsertOpenBoxDNS(name string, includeSuffix bool) error {
	if !plainOpenBoxDNSName(name) || (includeSuffix && name[0] == '.') {
		if includeSuffix {
			name = "+." + name
		}
		return b.Insert(name)
	}
	var key strings.Builder
	key.Grow(len(name) + 2)
	for i := len(name) - 1; i >= 0; i-- {
		key.WriteByte(name[i])
	}
	if name[0] == '.' {
		key.WriteByte(complexWildcardByte)
	}
	b.keys = append(b.keys, key.String())
	if includeSuffix {
		key.WriteString(".+")
		b.keys = append(b.keys, key.String())
	}
	return nil
}

func plainOpenBoxDNSName(name string) bool {
	if name == "" || name[len(name)-1] == '.' {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '-', c == '_':
		case c == '.' && (i == 0 || name[i-1] != '.'):
		default:
			return false
		}
	}
	return true
}
