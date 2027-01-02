// Copyright (c) 2026 Reliant Labs

/**
 * The one line at the top of the composer that says what a chat works in
 * (mockups-nav/new-chat-scope.png):
 *
 *   new chat, folder    "Folder chat · works across forge, reliant and
 *                       control-plane, checked out side by side on cloud-dev-2"
 *   new chat, project   "Project chat · works in reliant on cloud-dev-2. Start
 *                       in a folder to reach more repos."
 *   a folder chat       "Folder: Platform · forge, reliant and control-plane":
 *                       its projects as the folder was when it started (they
 *                       were snapshotted; editing the folder never moves them)
 *   an older chat       "Projects · reliant and docs": the projects attached
 *                       to it before folders, shown as they are, read-only
 *
 * Read-only by design: a chat's projects are chosen once, by its scope.
 */

import { ProjectMark } from "../Layout/ProjectMark";
import { listOfNames } from "../../lib/chatScope";
import { cn } from "../../lib/utils";
import { GroupMark, MemberMarks } from "./NewChatScopeChip";

export type ChatScopeStripProps =
  | {
      variant: "new-group";
      names: ReadonlyArray<string>;
      machineName?: string;
      /** Members cloned onto the machine before the chat starts. */
      cloneNames?: ReadonlyArray<string>;
    }
  | { variant: "new-project"; name: string; machineName?: string; groupsAvailable: boolean }
  | { variant: "group-chat"; groupName?: string; names: ReadonlyArray<string> }
  | { variant: "projects-chat"; names: ReadonlyArray<string> };

const STRIP = "mb-1 flex min-w-0 items-center gap-2 border-b border-border-subtle px-2 pb-2 pt-1 text-meta text-muted-foreground";

export function ChatScopeStrip(props: ChatScopeStripProps & { className?: string }) {
  const { className } = props;
  const lead = "shrink-0 font-medium text-foreground";
  switch (props.variant) {
    case "new-group": {
      const clone = props.cloneNames ?? [];
      return (
        <div className={cn(STRIP, className)} data-testid="chat-scope-strip" data-variant={props.variant}>
          <MemberMarks names={props.names} />
          <span className="min-w-0 truncate">
            <span className={lead}>Folder chat</span> · works across {listOfNames(props.names)}
            {props.machineName ? (
              <>
                , checked out side by side on <span className="font-medium text-foreground">{props.machineName}</span>
              </>
            ) : (
              ", side by side"
            )}
            {clone.length > 0 && (
              <>
                . {listOfNames(clone)} {clone.length === 1 ? "is" : "are"} cloned there first
              </>
            )}
          </span>
        </div>
      );
    }
    case "new-project":
      return (
        <div className={cn(STRIP, className)} data-testid="chat-scope-strip" data-variant={props.variant}>
          <ProjectMark name={props.name} />
          <span className="min-w-0 truncate">
            <span className={lead}>Project chat</span> · works in {props.name}
            {props.machineName && (
              <>
                {" "}
                on <span className="font-medium text-foreground">{props.machineName}</span>
              </>
            )}
            .{props.groupsAvailable && " Start in a folder to reach more repos."}
          </span>
        </div>
      );
    case "group-chat":
      return (
        <div
          className={cn(STRIP, className)}
          data-testid="chat-scope-strip"
          data-variant={props.variant}
          title="This chat's projects, as the folder was when the chat started"
        >
          <GroupMark />
          <span className="min-w-0 truncate">
            <span className={lead}>{props.groupName ? `Folder: ${props.groupName}` : "Folder chat"}</span>
            {props.names.length > 0 && <> · {listOfNames(props.names)}</>}
          </span>
        </div>
      );
    case "projects-chat":
      return (
        <div className={cn(STRIP, className)} data-testid="chat-scope-strip" data-variant={props.variant}>
          <MemberMarks names={props.names} />
          <span className="min-w-0 truncate">
            <span className={lead}>Projects</span> · {listOfNames(props.names)}
          </span>
        </div>
      );
  }
}
