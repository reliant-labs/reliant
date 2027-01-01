import { navigation } from "@reliantlabs/app-core/navigation";
import { Note, OrganizationControl, Screen, Section, WebRow, WithSession } from "./parts";
import { webOrgUrl } from "./web";

// A placeholder on purpose: no number is shown until it has a defined metric
// and source (reliant-labs/control-plane#7187).
export function InsightsScreen() {
  return (
    <Screen>
      <WithSession>
        {(session) => (
          <>
            <OrganizationControl session={session} />
            <Section title={navigation.analytics.label}>
              <WebRow
                title="Open your apps on the web"
                subtitle={`Choose an app, then ${navigation.analytics.label}.`}
                url={webOrgUrl(session.orgId, "/projects?show=apps")}
              />
            </Section>
            <Note>
              {navigation.analytics.label} isn’t in the app yet. Traffic, funnels and session
              replays are on the web, where you may be asked to sign in again.
            </Note>
          </>
        )}
      </WithSession>
    </Screen>
  );
}
