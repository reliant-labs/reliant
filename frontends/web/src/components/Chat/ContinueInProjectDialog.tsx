import { useRef, useState } from "react";
import Modal from "../forge-ui/modal";
import Button from "../forge-ui/button";
import { useProjects } from "@/hooks/project-queries";
import { useContinueChatInProject } from "@/hooks/chat-service-hooks_gen";
import { useListProjectDaemons } from "@/hooks/project-service-hooks_gen";
import { useDaemonStatus } from "@/hooks/useDaemonStatus";
import { ProjectInstallState } from "@/gen/reliant/v1/project_pb";
import { daemonStatusLabel } from "@/components/Automations/daemonChoices";
import { machineDisplayName } from "@/lib/machineName";
import { openChat } from "@/store/openChat";

export function ContinueInProjectDialog({ chatId, open, onClose, onContinued, currentProjectId }: { chatId: string; open: boolean; onClose: () => void; onContinued?: (chatId: string) => void; currentProjectId?: string }) {
  const { projects: allProjects, isLoading } = useProjects();
  const projects = allProjects.filter((project) => !project.viewer_access);
  const mutation = useContinueChatInProject();
  const projectDaemons = useListProjectDaemons({});
  const { daemons } = useDaemonStatus();
  const [choice, setChoice] = useState<string | null>(null);
  const [daemonId, setDaemonId] = useState("");
  const [error, setError] = useState("");
  const selected = choice ?? projects.find((project) => project.id === currentProjectId)?.id ?? "";
  const project = projects.find((item) => item.id === selected);
  const machines = (projectDaemons.data?.projectDaemons ?? []).filter((row) => row.projectId === selected && row.installState === ProjectInstallState.INSTALLED);
  // A disappeared project or checkout must never remain a hidden submission.
  const selectedDaemon = !project?.no_checkout && machines.some((row) => row.daemonId === daemonId) ? daemonId : "";
  const noMachine = daemonId === "__no_machine__" && !project?.no_checkout;
  const placement = noMachine ? "__no_machine__" : selectedDaemon;
  const placementUnavailable = Boolean(daemonId && !placement);
  const attempt = useRef<{ projectId: string; daemonId: string; id: string } | null>(null);
  const confirm = async () => {
    if (!project || placementUnavailable) return;
    setError("");
    try {
      if (!attempt.current || attempt.current.projectId !== selected || attempt.current.daemonId !== placement) attempt.current = { projectId: selected, daemonId: placement, id: crypto.randomUUID() };
      const result = await mutation.mutateAsync({ chatId, projectId: selected, continuationId: attempt.current.id, ...(selectedDaemon ? { daemonId: selectedDaemon } : {}), ...(noMachine ? { noMachine: true } : {}) });
      if (!result.chat) throw new Error("The new chat was not returned.");
      attempt.current = null;
      onClose();
      if (onContinued) onContinued(result.chat.id);
      else void openChat(result.chat);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not continue in this project");
    }
  };
  return <Modal open={open} onClose={onClose} title="Continue in a project"
    description="Create a separate project chat with a snapshot of the visible conversation text. Attachments and tool activity are not copied. The original stays unchanged; nothing runs until you send a message."
    size="md" footer={<div className="flex justify-end gap-2"><Button variant="ghost" onClick={onClose} disabled={mutation.isPending}>Cancel</Button><Button onClick={() => void confirm()} disabled={!project || placementUnavailable || mutation.isPending}>{mutation.isPending ? "Creating…" : "Create project chat"}</Button></div>}>
    <div className="space-y-3 px-6 py-4">
      {isLoading ? <p className="text-ui text-muted-foreground">Loading projects…</p> : projects.length === 0 ? <p className="text-ui text-muted-foreground">You have no projects yet.</p> :
        <fieldset className="max-h-80 overflow-y-auto" disabled={mutation.isPending}><legend className="text-ui font-medium">Project</legend>{projects.map(item => <label key={item.id} className={`flex w-full cursor-pointer items-center gap-3 rounded-md px-3 py-2 text-ui hover:bg-foreground/5 ${selected === item.id ? "bg-foreground/5" : ""}`}><input type="radio" name="continue-project" value={item.id} checked={selected === item.id} onChange={() => { attempt.current = null; setChoice(item.id); setDaemonId(""); }} />{item.name}</label>)}</fieldset>}
      {project && (project.no_checkout ? <p className="text-ui text-muted-foreground">No sandbox: this project has no checkout, so its chats cannot access project files.</p> : <div className="space-y-1">
        <label htmlFor="continue-sandbox" className="block text-ui font-medium">Sandbox</label>
        <select id="continue-sandbox" className="w-full rounded-md border border-border bg-background px-3 py-2 text-ui" value={placementUnavailable ? daemonId : placement} onChange={(event) => { attempt.current = null; setDaemonId(event.target.value); }} disabled={mutation.isPending}>
          {placementUnavailable && <option value={daemonId} disabled>Selected sandbox unavailable</option>}
          <option value="">Project default placement</option>
          <option value="__no_machine__">No sandbox</option>
          {machines.map((row) => { const daemon = daemons.find((item) => item.daemonId === row.daemonId); return <option key={row.daemonId} value={row.daemonId}>{row.daemonName || machineDisplayName(daemon ?? { daemonId: row.daemonId })} · {daemon ? daemonStatusLabel(daemon.status) : "status unknown"}</option>; })}
        </select>
        <p className="text-ui text-muted-foreground">Choose an installed sandbox to work with project files, use the project default placement, or choose no sandbox for web and integrations only. Offline or suspended sandboxes may need to reconnect or wake before work can start.</p>
        {projectDaemons.isLoading && <p className="text-ui text-muted-foreground">Loading project sandboxes…</p>}
        {projectDaemons.error && <p role="alert" className="text-ui text-destructive-ink">Could not load project sandboxes. Default placement is still available.</p>}
      </div>)}
      {error && <p role="alert" className="text-ui text-destructive-ink">{error}</p>}
    </div>
  </Modal>;
}
