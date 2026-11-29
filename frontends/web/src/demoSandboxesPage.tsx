/**
 * Agent sandboxes in the public demo (demoAgentsRoutes.tsx): the machines
 * section alone, in the frame Settings draws its sections in
 * (SettingsContent.tsx SettingsLayout), under the shell's page header so a
 * phone can reopen the nav. Its own lazy chunk, like every page of the demo:
 * the header pulls in the shell frame, which must stay out of the entry chunk
 * (scripts/demo/bundle-budget.json).
 */

import { MachinesSection } from './components/Settings/cloud/machines'
import { ShellPageHeader } from './components/Layout/shell/shellFrame'

export function SandboxesPage() {
  return (
    <div className="flex h-full min-h-0 flex-col bg-background">
      <ShellPageHeader>{null}</ShellPageHeader>
      <div className="overflow-auto px-4 py-6 sm:px-6 lg:px-8 lg:py-8">
        <div className="mx-auto w-full max-w-4xl" data-testid="demo-sandboxes">
          <MachinesSection />
        </div>
      </div>
    </div>
  )
}
