// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"net/url"
	"strconv"
	"strings"
)

// Compose networks: the social and forum networks whose own compose page an
// approved post opens in, prefilled, for a person to post there and record
// the URL (RecordItemPublication). Nothing is posted from Reliant. The value
// is stored as gtm_publications.integration_kind and shown as
// GtmChannel.compose_network.
const (
	NetworkLinkedIn   = "linkedin"
	NetworkX          = "x"
	NetworkBluesky    = "bluesky"
	NetworkReddit     = "reddit"
	NetworkHackerNews = "hacker-news"
)

// composeKeys maps a channel key to its compose network: the seeded keys
// (linkedin, x, reddit, hacker-news) and the obvious other spellings an org
// may have used. A channel whose key is not here has no compose network.
var composeKeys = map[string]string{
	"linkedin":    NetworkLinkedIn,
	"x":           NetworkX,
	"twitter":     NetworkX,
	"bluesky":     NetworkBluesky,
	"bsky":        NetworkBluesky,
	"reddit":      NetworkReddit,
	"hacker-news": NetworkHackerNews,
	"hackernews":  NetworkHackerNews,
	"hn":          NetworkHackerNews,
}

// composeHosts are the hosts a network's post URLs live on; a subdomain of
// one counts (www.linkedin.com, old.reddit.com, mobile.x.com).
var composeHosts = map[string][]string{
	NetworkLinkedIn:   {"linkedin.com"},
	NetworkX:          {"x.com", "twitter.com"},
	NetworkBluesky:    {"bsky.app"},
	NetworkReddit:     {"reddit.com", "redd.it"},
	NetworkHackerNews: {"news.ycombinator.com"},
}

// ComposeNetworkOf is the compose network of a channel with this key; "" for
// none.
func ComposeNetworkOf(channelKey string) string {
	return composeKeys[strings.ToLower(channelKey)]
}

// checkPostURL accepts an https URL on network's own host, as a person
// copies it after posting.
func checkPostURL(network, v string) error {
	const field = "post_url"
	if strings.TrimSpace(v) == "" {
		return invalid(field, "required")
	}
	if len(v) > MaxURLLen {
		return invalid(field, "at most 2048 characters")
	}
	u, err := url.Parse(v)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return invalid(field, "an https URL")
	}
	host := strings.ToLower(u.Hostname())
	hosts := composeHosts[network]
	for _, h := range hosts {
		if host == h || strings.HasSuffix(host, "."+h) {
			return nil
		}
	}
	return invalid(field, "a link to the post on "+strings.Join(hosts, " or "))
}

// composeHashVersion opens every composeHash input; a change to the format
// changes it.
const composeHashVersion = "gtm-compose-v1"

// composeHash is what a COMPOSE publication records as its approval_hash:
// the lowercase hex SHA-256 of "gtm-compose-v1", the item id, its revision,
// the network, title and body, each written as an 8-byte big-endian length
// and its bytes. It names the approved text the person took to the compose
// page (they may have edited it there before posting).
func composeHash(itemID string, revision int32, network, title, body string) string {
	h := sha256.New()
	for _, s := range []string{composeHashVersion, itemID, strconv.FormatInt(int64(revision), 10), network, title, body} {
		var n [8]byte
		binary.BigEndian.PutUint64(n[:], uint64(len(s)))
		h.Write(n[:])
		h.Write([]byte(s))
	}
	return hex.EncodeToString(h.Sum(nil))
}
