package statuspage

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// AgesAfter is how long an open page goes on stating its headline as the
// present. After it, with no script, the page's own stylesheet swaps the
// emphasis by colour alone: "Last known:" shows above the headline in the
// normal text colour while the headline's words turn muted, the banner's
// border and icon turn neutral, and every component's state word and icon,
// and each measured-problem card's state, turn neutral grey (the words stay:
// they were the last known states). The daily bars and the posted incidents
// and maintenance keep their colours: they are history a person or a probe
// dated. The "Reload for the latest" link beside "As of" is there from the
// start. A publisher may keep an unchanged page up to five minutes, so a
// page this old may still be current; it no longer claims to be.
//
// The clock is the page's CSS animation clock. It starts at the first frame
// the browser renders, not when the page arrives, so a page that arrives in
// a tab the browser freezes or never paints (opened in the background on a
// phone, say) starts counting only when it is first shown: a tab resumed
// from such a freeze shows the headline as current for up to AgesAfter more,
// though it is older. Measured in Chrome: once a page has rendered, its
// clock keeps counting while the tab is frozen, in the background, or held
// in the back/forward cache, and the headline has aged when it returns. Not
// measured: other browsers, and a computer's sleep. "As of", under the
// headline, is always there.
const AgesAfter = 2 * time.Minute

// palette is one theme's colours. Each theme is designed for its own
// background rather than inverted from the other: its canvas, panel,
// hairline and state colours are chosen for contrast there.
//
// Every text colour meets WCAG AA (4.5:1) on the canvas and the panel; the
// state icons, the bars that carry a state, and the focus ring meet 3:1
// against the panel they are drawn on (TestContrast, which reads them from
// the rendered page). The accent colour is not here: it is decoration only.
type palette struct {
	canvas, panel, line          string
	fg, body, muted              string // text: headings, prose, captions
	ok, warn, bad, maint         string // state text and icons
	okBar, warnBar, badBar       string // daily bars
	noneBar                      string // a day with no data: an empty slot
	lineWarn, lineBad, lineMaint string // the banner's border, tinted by state
	focus                        string
}

// dark is the page's dark palette: a near-black canvas, a panel a step
// lighter, hairlines barely above the panel.
var dark = palette{
	canvas: "#0a0a0f", panel: "#111118", line: "#25262f",
	fg: "#f4f4f5", body: "#b9b9c1", muted: "#9d9da6",
	ok: "#34d399", warn: "#fcd34d", bad: "#f87171", maint: "#8ab4f8",
	okBar: "#10b981", warnBar: "#fbbf24", badBar: "#ef4444", noneBar: "#34353f",
	lineWarn: "#6f571d", lineBad: "#6a2529", lineMaint: "#344b6e",
	focus: "#8ab4f8",
}

// light is the page's light palette: white panels on a faintly grey
// canvas, state colours deepened until they read on white.
var light = palette{
	canvas: "#f7f7f8", panel: "#ffffff", line: "#e4e4e9",
	fg: "#18181b", body: "#3f3f46", muted: "#5f5f6b",
	ok: "#067647", warn: "#a04d00", bad: "#c0262d", maint: "#0b5cc8",
	okBar: "#16a34a", warnBar: "#c97a00", badBar: "#dc2626", noneBar: "#d4d4dc",
	lineWarn: "#e9c46a", lineBad: "#f1a7a7", lineMaint: "#9ec1ee",
	focus: "#0b5cc8",
}

// vars is the palette as custom properties.
func (p palette) vars() string {
	return strings.Join([]string{
		"--canvas:" + p.canvas, "--panel:" + p.panel, "--line:" + p.line,
		"--fg:" + p.fg, "--body:" + p.body, "--muted:" + p.muted,
		"--ok:" + p.ok, "--warn:" + p.warn, "--bad:" + p.bad, "--maint:" + p.maint,
		"--ok-bar:" + p.okBar, "--warn-bar:" + p.warnBar, "--bad-bar:" + p.badBar, "--none-bar:" + p.noneBar,
		"--line-warn:" + p.lineWarn, "--line-bad:" + p.lineBad, "--line-maint:" + p.lineMaint,
		"--focus:" + p.focus,
	}, ";")
}

// layout is the page's stylesheet below its palette. It names colours only
// through the palette's custom properties.
//
// The page fits a 320px phone without sideways scrolling: 90 bars at their
// minimum width, with the gaps a narrow screen gets, fit the narrowest
// component (TestBarsFitAPhone); a state too long to sit beside its
// component's name drops below it; and any word, however long, may break.
//
// Every state reads without colour: an icon of its own shape and a word
// beside it, and a daily bar below 99.9% has a notch cut from its top,
// deeper below 99% (the legend shows the same).
//
// The headline ages (see [AgesAfter]): with no script and no refresh, a tab
// left open stops claiming the present. Every animation here waits
// AGES_AFTER and then flips only visibility or a border colour, so nothing
// moves and reduced motion keeps it. The banner's border and icon turn
// neutral, the "Last known:" above the headline shows, and the present-tense
// colours (headline, states) turn muted. "Last known:" always takes its
// space, hidden until then, so no line
// the reader is on moves. While hidden (visibility, not opacity) neither is
// read by a screen reader nor reached by the keyboard. Nothing announces the
// change.
const layout = `*{box-sizing:border-box}
body{margin:0;background:var(--canvas);color:var(--fg);font:16px/1.5 system-ui,-apple-system,"Segoe UI",Roboto,"Helvetica Neue",Arial,sans-serif;-webkit-font-smoothing:antialiased;overflow-wrap:break-word}
.wrap{max-width:48rem;margin:0 auto;padding:0 1.25rem}
@media (min-width:40rem){.wrap{padding:0 1.5rem}}
a{color:var(--fg);text-decoration-color:var(--muted);text-underline-offset:.2em}
a:hover{text-decoration-color:var(--fg)}
a:focus-visible{outline:2px solid var(--focus);outline-offset:2px;border-radius:2px}
.top{display:flex;flex-wrap:wrap;align-items:center;justify-content:space-between;gap:.75rem 1.5rem;padding-top:2.5rem;padding-bottom:2rem}
h1{display:flex;align-items:center;gap:.625rem;margin:0;font-size:1.25rem;font-weight:600;line-height:1.3}
.logo{display:block;height:1.5rem;width:auto}
.links{display:flex;flex-wrap:wrap;gap:.25rem 1.25rem;list-style:none;margin:0;padding:0;font-size:.875rem}
.links a,.foot a{color:var(--muted);text-decoration:none}
.links a:hover,.foot a:hover{color:var(--fg);text-decoration:underline}
.page{display:flex;flex-direction:column;gap:2.5rem;padding-bottom:4rem}
h2{margin:0;font-size:1rem;font-weight:600;line-height:1.5}
h3{margin:0;font-size:1rem;font-weight:600;text-wrap:balance}
.section{display:flex;flex-direction:column;gap:.75rem}
.s-operational{--tone:var(--ok)}.s-degraded{--tone:var(--warn)}.s-outage{--tone:var(--bad)}.s-maintenance{--tone:var(--maint)}.s-no_data{--tone:var(--muted)}
.icon{flex:none;color:var(--tone)}
.tone{color:var(--tone)}
.banner{display:flex;align-items:flex-start;gap:.75rem;background:var(--panel);border:1px solid var(--line);border-radius:.75rem;padding:.25rem 1.25rem 1rem;animation:aged 1ms AGES_AFTER forwards}
.banner.s-degraded{border-color:var(--line-warn)}.banner.s-outage{border-color:var(--line-bad)}.banner.s-maintenance{border-color:var(--line-maint)}
@keyframes aged{to{border-color:var(--line)}}
.mark{display:grid;flex:none;margin-top:1.40625rem}
.mark .icon{grid-area:1/1;width:1.125rem;height:1.125rem;animation:gone 1ms AGES_AFTER forwards}
.clock{grid-area:1/1;position:relative;width:1.125rem;height:1.125rem;border:2px solid;border-radius:50%;color:var(--muted);visibility:hidden;animation:shown 1ms AGES_AFTER forwards}
.clock::before{content:"";position:absolute;left:calc(50% - 1px);top:2px;width:2px;height:calc(50% - 2px);background:currentColor}
.clock::after{content:"";position:absolute;left:calc(50% - 1px);top:calc(50% - 1px);width:calc(50% - 2px);height:2px;background:currentColor}
.banner h2{font-size:1.125rem;line-height:1.5}
.known{display:block;font-size:.75rem;font-weight:500;line-height:1.5;color:var(--fg);visibility:hidden;animation:shown 1ms AGES_AFTER forwards}
.said,.state,.state .icon,.measured .tone,.measured .tone .icon{animation:dim 1ms AGES_AFTER forwards}
@keyframes dim{to{color:var(--muted)}}
.detail{margin:.25rem 0 0;font-size:.875rem;color:var(--body)}
.detail a{color:var(--body)}
.asof{margin:.25rem 0 0;font-size:.75rem;color:var(--muted)}
.asof a{color:var(--body)}
@keyframes shown{to{visibility:visible}}
.banner.unavailable{padding:1rem 1.25rem;animation:none}
.unavailable .mark{margin-top:.28125rem}
.unavailable .clock{visibility:visible;animation:none}
.reload{margin:.5rem 0 0;font-size:.875rem;color:var(--fg)}
@keyframes gone{to{visibility:hidden}}
.components{list-style:none;margin:0;padding:0;background:var(--panel);border:1px solid var(--line);border-radius:.75rem}
.component{display:flex;flex-direction:column;gap:.75rem;padding:1rem 1.25rem}
.component+.component{border-top:1px solid var(--line)}
.row{display:flex;flex-wrap:wrap;justify-content:space-between;align-items:baseline;gap:.25rem 1rem}
.row>div{flex:1 1 8rem;min-width:0}
.row h3{font-weight:500}
.desc{margin:.125rem 0 0;font-size:.875rem;color:var(--muted)}
.state{display:flex;flex-wrap:wrap;align-items:center;gap:0 .375rem;margin:0;font-size:.875rem;color:var(--tone)}
.note{font-size:.75rem;color:var(--muted)}
.bars{display:flex;gap:2px;list-style:none;margin:0;padding:0;height:2.25rem}
@media (max-width:40rem){.bars{gap:1px}}
.bar{flex:1;min-width:1px;border-radius:1.5px}
.b-ok{background:var(--ok-bar)}
.b-warn{background:var(--warn-bar);clip-path:polygon(0 0,50% 22%,100% 0,100% 100%,0 100%)}
.b-bad{background:var(--bad-bar);clip-path:polygon(0 0,50% 45%,100% 0,100% 100%,0 100%)}
.b-none{background:var(--none-bar)}
.b-maint{box-shadow:inset 0 -.25rem 0 var(--maint),inset 0 -.375rem 0 var(--panel)}
.summary{display:flex;justify-content:space-between;gap:.5rem;margin:0;font-size:.75rem;color:var(--muted)}
.uptime{color:var(--body)}
.legend{display:flex;flex-wrap:wrap;gap:.25rem 1rem;list-style:none;margin:0;padding:0;font-size:.75rem;color:var(--muted)}
.legend li{display:flex;align-items:center;gap:.375rem}
.swatch{display:block;width:.375rem;height:.875rem;border-radius:1.5px}
.notice{display:flex;flex-direction:column;gap:.25rem;background:var(--panel);border:1px solid var(--line);border-radius:.75rem;padding:1rem 1.25rem}
.meta{margin:0;font-size:.875rem;color:var(--muted)}
.meta .icon{vertical-align:-2px;margin-right:.25rem}
.i-minor{color:var(--warn)}.i-major,.i-critical{color:var(--bad)}.i-critical{font-weight:600}
.updates{display:flex;flex-direction:column;gap:1rem;list-style:none;margin:.75rem 0 0;padding:0 0 0 1rem;border-left:1px solid var(--line)}
.ustatus{display:flex;flex-wrap:wrap;align-items:baseline;gap:0 .5rem;font-size:.875rem}
.uword{font-weight:500}
.u-investigating{color:var(--bad)}.u-identified{color:var(--warn)}.u-monitoring,.u-in_progress{color:var(--maint)}.u-resolved,.u-completed{color:var(--ok)}.u-scheduled{color:var(--fg)}
.ustatus time{font-size:.75rem;color:var(--muted)}
.updates p{margin:.25rem 0 0;font-size:.875rem;color:var(--body)}
.empty{margin:0;font-size:.875rem;color:var(--muted)}
.foot{border-top:1px solid var(--line)}
.foot-in{display:flex;flex-wrap:wrap;justify-content:space-between;gap:.5rem 1.25rem;padding-top:1.5rem;padding-bottom:1.5rem;font-size:.875rem;color:var(--muted)}
.foot p{margin:0}
.sr{position:absolute;width:1px;height:1px;overflow:hidden;clip:rect(0 0 0 0);white-space:nowrap}
`

// printStyle prints every theme dark on white, and keeps the bars' colours
// (a browser drops backgrounds when printing unless told not to). Paper is
// read later, so it prints the aged page ("Last known:", neutral border,
// icon and states) and leaves out the reload link, which paper cannot follow.
var printStyle = "@media print{:root{color-scheme:light;" + light.vars() + ";--canvas:#ffffff}" +
	".banner{animation:none;border-color:var(--line)}.mark .icon{animation:none;visibility:hidden}.clock,.known{animation:none;visibility:visible}" +
	".said,.state,.state .icon,.measured .tone,.measured .tone .icon{animation:none;color:var(--muted)}" +
	".again{display:none}" +
	".bar,.swatch{-webkit-print-color-adjust:exact;print-color-adjust:exact}" +
	".component,.notice{break-inside:avoid}}\n"

// stylesheet is the page's whole <style>: the theme's palette, the layout,
// the accent (only when the page declares one) and the print rules. The
// accent colour is a validated #rrggbb and is only ever the thin stripe at
// the top of the page: never text, a state, or the focus ring.
func stylesheet(theme Theme, accent string) string {
	var b strings.Builder
	switch theme {
	case ThemeDark:
		fmt.Fprintf(&b, ":root{color-scheme:dark;%s}\n", dark.vars())
	case ThemeLight:
		fmt.Fprintf(&b, ":root{color-scheme:light;%s}\n", light.vars())
	default:
		fmt.Fprintf(&b, ":root{color-scheme:light;%s}\n", light.vars())
		fmt.Fprintf(&b, "@media (prefers-color-scheme:dark){:root{color-scheme:dark;%s}}\n", dark.vars())
	}
	b.WriteString(strings.ReplaceAll(layout, "AGES_AFTER", strconv.Itoa(int(AgesAfter/time.Second))+"s"))
	if accent != "" {
		fmt.Fprintf(&b, ":root{--accent:%s}\nbody{border-top:3px solid var(--accent)}\n", accent)
	}
	b.WriteString(printStyle)
	return b.String()
}

// colorScheme is the page's color-scheme meta value, and themeColors its
// theme-color metas (a media query each, for auto).
func colorScheme(theme Theme) (scheme string, colors []themeColor) {
	switch theme {
	case ThemeDark:
		return "dark", []themeColor{{Color: dark.canvas}}
	case ThemeLight:
		return "light", []themeColor{{Color: light.canvas}}
	default:
		return "light dark", []themeColor{
			{Media: "(prefers-color-scheme: light)", Color: light.canvas},
			{Media: "(prefers-color-scheme: dark)", Color: dark.canvas},
		}
	}
}

type themeColor struct {
	Media string
	Color string
}
