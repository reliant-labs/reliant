package obsquery

// Which browser spans a bot sent. A crawler that renders the page runs the
// browser SDK like any visitor, so its page views, errors and web vitals land
// in otel_traces beside the people's: in prod one AI search crawler made 162
// of a frontend's 211 LCP measurements in a week, and moved its p75 from 6.3s
// to 12.7s. A read that speaks for the people using a frontend (VitalsHuman,
// the FrontendLCPPoor alert) leaves these spans out with BotClientSQL.

// botUserAgentPattern is the RE2 a User-Agent matches when it says itself
// that it is a bot, crawler, spider or headless browser. Only such a clear
// signal counts: nothing is inferred from the platform, so a plain Linux
// desktop that looks automated is still a person.
//
// "bot" matches unless it ends "cubot", a phone brand ("Android 13; CUBOT
// X70"): RE2 has no lookbehind, so the pattern spells it out, "bot" after
// anything but a "u", or "ubot" after anything but a "c".
const botUserAgentPattern = `(?i)(^|[^u])bot|(^|[^c])ubot|crawl|spider|headless`

// BotClientSQL is a ClickHouse condition over one otel_traces span, true when
// its client is a bot: Reliant Cloud's ingest typed the request's User-Agent a
// bot (the reliant.device.type resource attribute), or the User-Agent itself
// (user_agent.name and user_agent.original) names a bot, crawler, spider or
// headless browser (botUserAgentPattern). The User-Agent half
// stays because the ingest's classifier types HeadlessChrome a desktop and,
// on rows stored before it learned better, Bytespider a mobile.
//
// A span with neither attribute (the local ClickStack, another backend, a row
// the ingest did not type) is not a bot's: an unknown client counts as a
// person, never as nothing.
func BotClientSQL() string {
	return "(ResourceAttributes['reliant.device.type'] = 'bot' OR match(concat(ResourceAttributes['user_agent.name'], ' ', ResourceAttributes['user_agent.original']), '" + botUserAgentPattern + "'))"
}
