import { navigation } from "@reliantlabs/app-core/navigation";
import { LibraryFooter } from "../../components/library-footer";
import { useShell } from "../context";
import { Note, OrganizationControl, Row, Screen, Section, WebRow } from "./parts";
import { WEB } from "./web";

// Account and help stay reachable whatever state the organization is in: this
// is where a person goes when something else is not working.
export function MoreScreen() {
  const session = useShell()?.session;
  return (
    <Screen>
      <Section title="Account">
        <Row title={session?.email || "Signed in to Reliant"} />
      </Section>
      {session ? <OrganizationControl session={session} /> : null}
      <Section title={navigation.settings.label}>
        <WebRow
          title={`${navigation.settings.label} on the web`}
          subtitle="Providers, billing, members and notifications"
          url={`${WEB}${navigation.settings.path}`}
        />
      </Section>
      <Section title={`${navigation.help.label} & Support`}>
        <WebRow title="Documentation" url="https://docs.reliantlabs.io/" />
        <WebRow
          title="Email support"
          subtitle="support@reliantlabs.io"
          url="mailto:support@reliantlabs.io?subject=Reliant%20mobile"
        />
        <WebRow title="Privacy policy" url="https://reliantlabs.io/privacy" />
        <WebRow title="Terms of service" url="https://reliantlabs.io/terms" />
      </Section>
      {session ? (
        <LibraryFooter logout={session.logout} />
      ) : (
        <Note>Sign out is available once your account has loaded.</Note>
      )}
    </Screen>
  );
}
