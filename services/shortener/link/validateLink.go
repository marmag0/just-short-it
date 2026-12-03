package link

import (
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/net/idna"
	"golang.org/x/net/publicsuffix"
)

var domainLabelRegex = regexp.MustCompile(
	`^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`,
)

func InitialLinkValid(link string) (bool, string) {
	if len(link) < 3 {
		return false, "fewer than 3 characters"
	} else if len(link) > 32 {
		return false, "more than 32 characters"
	}

	for i := 0; i < len(link); i++ {
		c := link[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if !isAlphaNum {
			return false, "disallowed characters"
		}
	}

	return true, ""
}

func ValidateURL(rawURL string) (bool, string) {
	rawURL = strings.TrimSpace(rawURL)

	lower := strings.ToLower(rawURL)
	if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
		return false, "missing protocol prefix"
	}

	u, err := url.Parse(rawURL)
	if err != nil {
		return false, "invalid URL syntax"
	}

	if u.Hostname() == "" {
		return false, "missing hostname"
	}

	if u.User != nil {
		return false, "user credentials not allowed"
	}

	if port := u.Port(); port != "" {
		p, err := strconv.Atoi(port)
		if err != nil || p < 1 || p > 65535 {
			return false, "invalid port number"
		}
	}

	host, err := idna.Lookup.ToASCII(u.Hostname())
	if err != nil {
		return false, "invalid international domain"
	}

	labels := strings.Split(host, ".")

	if len(labels) < 2 {
		return false, "missing domain suffix"
	}

	if len(host) > 253 {
		return false, "domain name too long"
	}

	for _, label := range labels {
		if !domainLabelRegex.MatchString(label) {
			return false, "invalid domain label"
		}
	}

	tld := strings.ToLower(labels[len(labels)-1])
	_, icann := publicsuffix.PublicSuffix(tld)

	if !icann {
		return false, "unrecognized top-level domain"
	}

	return true, ""
}
