package eventfeed

import (
	"math"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// Placement of a candidate against an org's location rule (deterministic;
// the model judges high value elsewhere, not this package).
type Placement string

const (
	PlacementHome     Placement = "home"
	PlacementFlagship Placement = "flagship"
	PlacementOnline   Placement = "online"
	PlacementUnknown  Placement = "unknown"
)

// Home is an org's location rule.
type Home struct {
	// Cities match Event.City or Event.Venue case-, space-, punctuation- and
	// diacritic-insensitively, as a whole-word run: "Miami" matches the City
	// "Miami, FL" and the Venue "5400 NE 4th Ct, Miami, FL 33137".
	Cities   []string
	Lat, Lon *float64
	RadiusKm int // with Lat/Lon: an event with coordinates within it is home
	// Flagships match conservatively: every word of a flagship's normalized
	// name must be a word of the event's normalized name, so "AWS re:Invent"
	// matches "AWS re:Invent 2027" but "KubeCon NA" does not match "KubeCon +
	// CloudNativeCon North America" (list "KubeCon North America" instead).
	Flagships []string
}

// Place ranks home (city match or within radius) > flagship > online
// (Online and not home) > unknown.
func Place(e Event, h Home) Placement {
	if isHome(e, h) {
		return PlacementHome
	}
	words := map[string]bool{}
	for _, w := range strings.Fields(normalize(e.Name)) {
		words[w] = true
	}
	for _, f := range h.Flagships {
		fw := strings.Fields(normalize(f))
		if len(fw) == 0 {
			continue
		}
		all := true
		for _, w := range fw {
			if !words[w] {
				all = false
				break
			}
		}
		if all {
			return PlacementFlagship
		}
	}
	if e.Online {
		return PlacementOnline
	}
	return PlacementUnknown
}

func isHome(e Event, h Home) bool {
	if h.Lat != nil && h.Lon != nil && h.RadiusKm > 0 && e.Lat != nil && e.Lon != nil &&
		DistanceKm(*h.Lat, *h.Lon, *e.Lat, *e.Lon) <= float64(h.RadiusKm) {
		return true
	}
	city := " " + normalize(e.City) + " "
	venue := " " + normalize(e.Venue) + " "
	for _, c := range h.Cities {
		n := normalize(c)
		if n == "" {
			continue
		}
		n = " " + n + " "
		if strings.Contains(city, n) || strings.Contains(venue, n) {
			return true
		}
	}
	return false
}

// normalize lower-cases, strips diacritics and turns every run of
// non-letters/digits into one space.
func normalize(s string) string {
	var b strings.Builder
	space := true
	for _, r := range norm.NFD.String(s) {
		switch {
		case unicode.Is(unicode.Mn, r):
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(unicode.ToLower(r))
			space = false
		default:
			if !space {
				b.WriteByte(' ')
				space = true
			}
		}
	}
	return strings.TrimSpace(b.String())
}

// DistanceKm is the haversine great-circle distance.
func DistanceKm(lat1, lon1, lat2, lon2 float64) float64 {
	const earthKm = 6371.0
	rad := func(d float64) float64 { return d * math.Pi / 180 }
	dLat, dLon := rad(lat2-lat1), rad(lon2-lon1)
	a := math.Sin(dLat/2)*math.Sin(dLat/2) +
		math.Cos(rad(lat1))*math.Cos(rad(lat2))*math.Sin(dLon/2)*math.Sin(dLon/2)
	return 2 * earthKm * math.Asin(math.Min(1, math.Sqrt(a)))
}
