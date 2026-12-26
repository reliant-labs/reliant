// Copyright (c) 2025 Reliant Labs

/**
 * Add project — a dialog over whatever the user is doing, opened from the
 * sidebar's project menu, Settings → Projects, the new-chat project chip, the
 * Add Project shortcut and the tray (store/addProjectDialogStore). It replaces
 * the full-page project picker: adding a project never takes the chat window
 * away.
 *
 * New project leads (NewProjectForm: a name, optional, and Reliant makes the
 * folder). Then Clone a repository (choose the machine, then the repository)
 * and Open a folder (the native dialog in Electron; the in-app folder browser,
 * which also takes a typed path, in the browser). With no machine at all, none
 * of them can run, so the dialog leads with the step that fixes it: Connect a
 * machine (chatSetupPath: Settings › Machines, which creates a cloud machine
 * or pairs the person's computer; the wizard for one not yet onboarded).
 * Start without a repo (a project with no checkout) is a quiet link under the
 * choices; with no machine it is offered inside New project, which says that
 * such a project can never hold files.
 */

import { useCallback, useEffect, useState } from "react";
import { ArrowLeft, Laptop, Loader2 } from "lucide-react";

import Button from "../forge-ui/button";
import Input from "../forge-ui/input";
import Modal from "../forge-ui/modal";
import { cn } from "../../lib/utils";
import { useGuideClearance } from "../Onboarding/guideClearance";
import { useAddProjectDialogStore } from "../../store/addProjectDialogStore";
import { AddProjectOptions } from "./AddProjectOptions";
import { CloneTargetPicker } from "./CloneTargetPicker";
import { DirectoryPicker } from "./DirectoryPicker";
import { NewProject } from "./NewProjectForm";
import { RepoSelector } from "./RepoSelector";
import { pickerButton } from "./picker/buttonStyles";
import {
  ADD_PROJECT_LABEL,
  CLONE_REPOSITORY_LABEL,
  CONNECT_MACHINE_LABEL,
  NEW_PROJECT_LABEL,
  NO_CHECKOUT_PROJECT_COPY,
  NO_CHECKOUT_PROJECT_LABEL,
  PROJECT_DEFINITION,
  PROJECT_NEEDS_MACHINE_COPY,
} from "./projectCopy";
import { useAddProject } from "./useAddProject";
import { chatSetupPath } from "../OnboardingFlow/onboardingGatePolicy";
import { useChatSetup } from "../OnboardingFlow/useChatSetup";
import { demoAccountDialog } from "@/lib/demoLayer";

type Step = "choose" | "create" | "clone" | "new";

export function AddProjectDialog() {
  const isOpen = useAddProjectDialogStore((state) => state.isOpen);
  const method = useAddProjectDialogStore((state) => state.method);
  const repoUrl = useAddProjectDialogStore((state) => state.repoUrl);
  const fallbackFocus = useAddProjectDialogStore((state) => state.fallbackFocus);
  const close = useAddProjectDialogStore((state) => state.closeAddProject);
  const draftName = useAddProjectDialogStore((state) => state.draftName);
  const setDraftName = useAddProjectDialogStore((state) => state.setDraftName);
  const [step, setStep] = useState<Step>("choose");
  const [isBrowsingFolders, setIsBrowsingFolders] = useState(false);
  // A name carried into Start without a repo from New project.
  const [chatOnlyName, setChatOnlyName] = useState("");

  const handleClose = useCallback(() => {
    setStep("choose");
    close();
    // A touch-opened popover can be gone before the modal records its opener.
    // Wait for the modal to release the drawer's inert state before restoring.
    if (fallbackFocus) {
      requestAnimationFrame(() => {
        if (document.activeElement === document.body) fallbackFocus();
      });
    }
  }, [close, fallbackFocus]);

  const {
    actions,
    daemons,
    machineReachable,
    daemonLoading,
    cloudDaemons,
    folderDaemonId,
    effectiveCloneDaemonId,
    setChosenCloneDaemonId,
    cloneRepo,
    openFolderPath,
    createNewProject,
    createNoCheckoutProject,
    cloneStatus,
  } = useAddProject({
    onAdded: handleClose,
    onChooseCreate: () => setStep("create"),
    onChooseClone: () => setStep("clone"),
    onChooseNew: () => {
      setChatOnlyName("");
      setStep("new");
    },
    onChooseFolderInBrowser: () => {
      // The folder browser is its own dialog; this one steps aside for it.
      close();
      setIsBrowsingFolders(true);
    },
  });

  const statusBottom = useGuideClearance(!!cloneStatus, { width: Infinity });

  // No machine at all (and the list has answered): both methods are blocked,
  // and the way forward is connecting one.
  const needsMachine = !machineReachable;
  const setup = useChatSetup();
  const connectHref = chatSetupPath(setup === "onboard" ? "onboard" : "connect-machine");

  // Wait for the machine list before taking the Clone shortcut, and return
  // to the choices if it settles empty: that is where Connect a machine is.
  useEffect(() => {
    if (!isOpen || method !== "clone") return;
    setStep(!daemonLoading && !needsMachine ? "clone" : "choose");
  }, [isOpen, method, daemonLoading, needsMachine]);

  useEffect(() => {
    if (isOpen && (method === "new" || method === "create")) setStep(method);
  }, [isOpen, method]);

  const openAction = actions.find((a) => a.kind === "open");
  useEffect(() => {
    if (!isOpen || !method) return;
    if (method === "folder" && openAction && !openAction.disabled) {
      // Straight to the folder chooser: the native dialog, or the in-app
      // browser. This dialog has nothing to add on top of either.
      close();
      openAction.onClick();
    }
    // Only on open: the actions are rebuilt every render.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [isOpen, method]);

  return (
    <>
      <Modal
        open={isOpen}
        onClose={handleClose}
        title={
          step === "create"
            ? NEW_PROJECT_LABEL
            : step === "clone"
              ? CLONE_REPOSITORY_LABEL
              : step === "new"
                ? NO_CHECKOUT_PROJECT_LABEL
                : ADD_PROJECT_LABEL
        }
        description={step === "choose" ? PROJECT_DEFINITION : undefined}
        size={step === "clone" ? "lg" : "md"}
        headerActions={
          step !== "choose" && method !== step ? (
            <button
              type="button"
              onClick={() => setStep("choose")}
              className={pickerButton("ghost", "sm")}
              data-testid="add-project-back"
            >
              <ArrowLeft className="h-3.5 w-3.5" aria-hidden="true" />
              Back
            </button>
          ) : undefined
        }
      >
        <div className="forge-ui" data-testid="add-project-dialog">
          {step === "choose" ? (
            <div className="flex flex-col gap-3">
              {needsMachine && <ConnectMachineFirst href={connectHref} onGo={handleClose} />}
              <AddProjectOptions actions={actions} />
            </div>
          ) : step === "create" ? (
            <NewProject
              daemons={daemons}
              loading={daemonLoading}
              initialName={draftName}
              connectHref={connectHref}
              onCreate={async (request) => {
                await createNewProject(request);
                setDraftName("");
              }}
              onConnect={(name) => {
                setDraftName(name);
                handleClose();
              }}
              onChat={handleClose}
              onChatOnlyProject={(name) => {
                setChatOnlyName(name);
                setStep("new");
              }}
            />
          ) : step === "new" ? (
            <NoCheckoutProjectForm initialName={chatOnlyName} onCreate={createNoCheckoutProject} />
          ) : (
            <>
              {/* The target comes FIRST: which machine the checkout lands on
                  is a decision about the clone. Renders nothing when there is
                  only one candidate. */}
              <CloneTargetPicker
                daemons={cloudDaemons}
                selectedDaemonId={effectiveCloneDaemonId}
                onSelect={setChosenCloneDaemonId}
              />
              <RepoSelector
                key={repoUrl ?? ""}
                onSelect={(repo) => void cloneRepo(repo)}
                analyticsPhase="add_project"
                initialUrl={repoUrl ?? undefined}
              />
            </>
          )}
        </div>
      </Modal>

      <DirectoryPicker
        isOpen={isBrowsingFolders}
        daemonId={folderDaemonId}
        onClose={() => setIsBrowsingFolders(false)}
        onSelect={(path, daemonId) => {
          setIsBrowsingFolders(false);
          void openFolderPath(path, daemonId);
        }}
      />

      {cloneStatus && (
        <div
          role="status"
          className={cn(
            "fixed left-1/2 z-50 flex -translate-x-1/2 items-center gap-2",
            "rounded-lg border border-border bg-card px-3 py-2 text-sm text-foreground shadow-lg",
          )}
          style={{ bottom: statusBottom }}
        >
          <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" />
          {cloneStatus}
        </div>
      )}
    </>
  );
}

/** A project's files need a machine and there is none: the one step that unblocks them. */
function ConnectMachineFirst({ href, onGo }: { href: string; onGo: () => void }) {
  return (
    <section
      aria-labelledby="add-project-needs-machine"
      className="flex flex-col items-start gap-3 rounded-xl border border-border/60 bg-surface-sunken p-4 sm:flex-row sm:items-center"
      data-testid="add-project-needs-machine"
    >
      <Laptop className="h-4 w-4 shrink-0 text-ink-muted max-sm:hidden" aria-hidden="true" />
      <div className="min-w-0 flex-1">
        <h3 id="add-project-needs-machine" className="text-ui font-medium text-ink">
          A project&apos;s files need a machine
        </h3>
        <p className="text-ui text-ink-muted">{PROJECT_NEEDS_MACHINE_COPY}</p>
      </div>
      <Button variant="primary" size="sm" href={href} onClick={onGo} data-testid="add-project-connect-machine">
        {CONNECT_MACHINE_LABEL}
      </Button>
    </section>
  );
}

/** Start without a repo: a name is all a project with no checkout needs. */
function NoCheckoutProjectForm({ initialName, onCreate }: { initialName: string; onCreate: (name: string) => Promise<void> }) {
  const [name, setName] = useState(initialName);
  const [busy, setBusy] = useState(false);
  const submit = async () => {
    if (!name.trim() || busy) return;
    setBusy(true);
    try {
      await onCreate(name);
    } catch {
      // createProject toasts the failure; the form stays for another try.
    } finally {
      setBusy(false);
    }
  };
  return (
    <form
      className="flex flex-col gap-3"
      onSubmit={(e) => {
        e.preventDefault();
        void submit();
      }}
      data-testid="add-project-no-checkout-form"
    >
      <p className="text-ui text-ink-muted">{NO_CHECKOUT_PROJECT_COPY}</p>
      <Input
        aria-label="Project name"
        placeholder="Project name"
        value={name}
        onChange={(e) => setName(e.target.value)}
        autoFocus
        data-testid="add-project-no-checkout-name"
      />
      <div className="flex justify-end">
        <Button type="submit" variant="primary" size="sm" disabled={!name.trim() || busy} data-testid="add-project-no-checkout-create">
          Create project
        </Button>
      </div>
    </form>
  );
}

/**
 * The app-global mount (routes.tsx). The dialog reads the machine list and
 * the GitHub credential, so it mounts on its first open — never on the
 * signed-out routes — and then stays, so a clone or folder browse it started
 * can finish after it closes.
 */
export function AddProjectDialogHost() {
  const isOpen = useAddProjectDialogStore((state) => state.isOpen);
  const close = useAddProjectDialogStore((state) => state.closeAddProject);
  const [mounted, setMounted] = useState(isOpen);
  useEffect(() => {
    if (isOpen) setMounted(true);
  }, [isOpen]);
  // The public demo has no projects of its own to add (lib/demoLayer.ts):
  // every Add project opens its sign-up dialog instead.
  const DemoDialog = demoAccountDialog();
  if (DemoDialog) return <DemoDialog entry="add-project" open={isOpen} onClose={close} />;
  return mounted ? <AddProjectDialog /> : null;
}
