// Package steamid parses the Steam account identifiers that SourceMod accepts.
package steamid

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
)

const (
	steam64Base  = 76561197960265728
	maxAccountID = 1<<32 - 1
)

// Parse accepts a SteamID64, STEAM_0/STEAM_1 or [U:1:n] identity and returns
// its canonical STEAM_1 and SteamID64 forms. Surrounding spaces are ignored.
func Parse(raw string) (steam2, steam64 string, ok bool) {
	if strings.IndexFunc(raw, unicode.IsControl) >= 0 {
		return "", "", false
	}
	s := strings.Trim(raw, " ")
	if s == "" {
		return "", "", false
	}
	if n, ok := ParseSteam64(s); ok {
		return formatSteam2(n - steam64Base), strconv.FormatUint(n, 10), true
	}
	if rest, hasPrefix := strings.CutPrefix(s, "STEAM_0:"); hasPrefix {
		return parseSteam2Parts(rest)
	}
	if rest, hasPrefix := strings.CutPrefix(s, "STEAM_1:"); hasPrefix {
		return parseSteam2Parts(rest)
	}
	inner := s
	if strings.HasPrefix(s, "[") {
		if !strings.HasSuffix(s, "]") {
			return "", "", false
		}
		inner = s[1 : len(s)-1]
	} else if strings.HasSuffix(s, "]") {
		return "", "", false
	}
	if acctStr, hasPrefix := strings.CutPrefix(inner, "U:1:"); hasPrefix && isDigits(acctStr) {
		acct, err := strconv.ParseUint(acctStr, 10, 64)
		if err != nil || acct == 0 || acct > maxAccountID {
			return "", "", false
		}
		return formatSteam2(acct), strconv.FormatUint(steam64Base+acct, 10), true
	}
	return "", "", false
}

// ParseSteam64 parses a 17-digit SteamID64 for an individual account.
func ParseSteam64(id string) (uint64, bool) {
	if len(id) != 17 || id[0] != '7' {
		return 0, false
	}
	n, err := strconv.ParseUint(id, 10, 64)
	if err != nil || n <= steam64Base || n > steam64Base+maxAccountID {
		return 0, false
	}
	return n, true
}

func parseSteam2Parts(rest string) (steam2, steam64 string, ok bool) {
	yStr, zStr, hasColon := strings.Cut(rest, ":")
	if !hasColon || (yStr != "0" && yStr != "1") || !isDigits(zStr) {
		return "", "", false
	}
	z, err := strconv.ParseUint(zStr, 10, 64)
	if err != nil {
		return "", "", false
	}
	y := uint64(yStr[0] - '0')
	if z > (maxAccountID-y)/2 {
		return "", "", false
	}
	accountID := z*2 + y
	if accountID == 0 {
		return "", "", false
	}
	return formatSteam2(accountID), strconv.FormatUint(steam64Base+accountID, 10), true
}

func formatSteam2(accountID uint64) string {
	return fmt.Sprintf("STEAM_1:%d:%d", accountID&1, accountID>>1)
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
