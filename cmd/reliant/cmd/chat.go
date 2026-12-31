// Copyright (c) 2025 Reliant Labs
package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/reliant-labs/reliant/cmd/reliant/cliconn"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/gen/reliant/v1/reliantv1connect"
)

// `reliant chat` reads your chats and moves one to another machine: what the
// app's chat header machine picker does (ChatService.SetChatDaemon). Before
// it, a script could not see which machine a chat runs on, and an agent or a
// person in a terminal could not repin one.

// chatClient is the slice of the ChatService client `reliant chat` needs;
// reliantv1connect.ChatServiceClient satisfies it.
type chatClient interface {
	ListChats(context.Context, *connect.Request[reliantv1.ListChatsRequest]) (*connect.Response[reliantv1.ListChatsResponse], error)
	GetChat(context.Context, *connect.Request[reliantv1.GetChatRequest]) (*connect.Response[reliantv1.GetChatResponse], error)
	SetChatDaemon(context.Context, *connect.Request[reliantv1.SetChatDaemonRequest]) (*connect.Response[reliantv1.SetChatDaemonResponse], error)
	ListChatPullRequests(context.Context, *connect.Request[reliantv1.ListChatPullRequestsRequest]) (*connect.Response[reliantv1.ListChatPullRequestsResponse], error)
}

// machineLister is the slice of the DaemonRegistryService client that names
// machines.
type machineLister interface {
	ListDaemons(context.Context, *connect.Request[reliantv1.ListDaemonsRequest]) (*connect.Response[reliantv1.ListDaemonsResponse], error)
}

func newChatCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "chat",
		Short: "List your chats, and see or change the machine a chat runs on",
		Long: `List your chats, show one, and move a chat to another of your machines.

A chat runs its tools on one machine: the one picked in the chat header, else
your default machine. A chat in a branch workspace stays on the machine that
holds the workspace's checkout; moving it elsewhere is refused.`,
	}
	cmd.AddCommand(newChatListCmd(), newChatShowCmd(), newChatSetMachineCmd())
	return cmd
}

// chatClients dials the ChatService and the machine registry as the CLI
// login.
var chatClients = func(cmd *cobra.Command) (chatClient, machineLister, *cliconn.Connection, error) {
	conn, err := cliconn.ResolveConnection(cmd)
	if err != nil {
		return nil, nil, nil, err
	}
	return reliantv1connect.NewChatServiceClient(conn.HTTPClient(), conn.ServerURL), newDaemonRegistryClient(conn), conn, nil
}

func newChatListCmd() *cobra.Command {
	var (
		projectID  string
		limit      int32
		jsonOutput bool
	)
	cmd := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List your chats (not archived ones) with the machine each runs on",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			chats, machines, conn, err := chatClients(cmd)
			if err != nil {
				return err
			}
			// ListChats is the sidebar's list: archived chats are never in
			// it, and it returns the most recent chats up to the limit (the
			// server's default is chatListDefaultLimit). This reads its first
			// page only. A full page may not be every chat, so the command
			// says so rather than presenting it as complete.
			want := limit
			if want <= 0 {
				want = chatListDefaultLimit
			}
			req := &reliantv1.ListChatsRequest{ProjectId: projectID, Limit: proto.Int32(want)}
			resp, err := chats.ListChats(cmd.Context(), connect.NewRequest(req))
			if err != nil {
				return conn.Annotate(fmt.Errorf("listing chats: %w", err))
			}
			list := resp.Msg.GetChats()
			if len(list) >= int(want) {
				fmt.Fprintf(cmd.ErrOrStderr(), "Showing the %d most recently active chats; there may be more: pass --limit to list more.\n", len(list))
			}
			if jsonOutput {
				return writeChatsJSON(cmd.OutOrStdout(), list)
			}
			return printChats(cmd.OutOrStdout(), list, machineNames(cmd.Context(), machines))
		},
	}
	cmd.Flags().StringVar(&projectID, "project", "", "List only this project's chats (a project id; default: every project)")
	cmd.Flags().Int32Var(&limit, "limit", chatListDefaultLimit, "Most chats to list, most recently active first")
	cmd.Flags().BoolVar(&jsonOutput, "json", false, "Print the chats as JSON")
	return cmd
}

// chatListDefaultLimit is how many chats `reliant chat list` asks for by
// default: the server's own default page.
const chatListDefaultLimit = 100

func newChatShowCmd() *cobra.Command {
	var jsonOutput bool
	cmd := &cobra.Command{
		Use:   "show <chat-id>",
		Short: "Show one chat: its project, workspace, machine and pull requests",
		Long: `Shows one chat: its project, workspace and machine, and the pull requests
opened from it. Those are the ones Reliant opened, and the ones an agent
opened with "gh pr create" in the chat's shell. One opened by a background
command appears once the command has ended.

Pull requests are listed to the chat's owner only.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			chats, machines, conn, err := chatClients(cmd)
			if err != nil {
				return err
			}
			resp, err := chats.GetChat(cmd.Context(), connect.NewRequest(&reliantv1.GetChatRequest{ChatId: strings.TrimSpace(args[0])}))
			if err != nil {
				return conn.Annotate(fmt.Errorf("reading chat: %w", err))
			}
			prs, err := chatPullRequests(cmd.Context(), chats, resp.Msg.GetChat().GetId())
			if err != nil {
				// The chat itself was read: show it, and say what is missing.
				fmt.Fprintf(cmd.ErrOrStderr(), "Could not read the chat's pull requests: %v\n", err)
			}
			if jsonOutput {
				return writeChatJSON(cmd.OutOrStdout(), resp.Msg.GetChat(), prs)
			}
			return printChat(cmd.OutOrStdout(), resp.Msg.GetChat(), machineNames(cmd.Context(), machines), prs)
		},
	}
	cmd.Flags().BoolVar(&jsonOutput, "json", false, "Print the chat as JSON")
	return cmd
}

// chatPullRequests is the pull requests opened from a chat. None, and no
// error, from a server that cannot say: one older than the rpc, or one asked
// about a chat that is not the caller's own.
func chatPullRequests(ctx context.Context, chats chatClient, chatID string) ([]*reliantv1.ChatPullRequest, error) {
	resp, err := chats.ListChatPullRequests(ctx, connect.NewRequest(&reliantv1.ListChatPullRequestsRequest{ChatId: chatID}))
	switch connect.CodeOf(err) {
	case connect.CodeUnimplemented, connect.CodeNotFound:
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return resp.Msg.GetPullRequests(), nil
}

func newChatSetMachineCmd() *cobra.Command {
	var clear bool
	cmd := &cobra.Command{
		Use:   "set-machine <chat-id> [machine]",
		Short: "Run a chat's tools on another of your machines",
		Long: `Pins a chat to one of your machines, named by id or by name, as the machine
picker in the chat header does. Its next turn runs there, a run in progress
included; a command already running finishes where it started. --clear
removes the pin, so the chat follows your default machine again.

The machine must be yours and, when the project tracks where it is installed,
have the project. A chat in a branch workspace cannot leave the machine that
holds its checkout.`,
		Example: `  reliant chat set-machine 1ea43ece-… build-box
  reliant chat set-machine 1ea43ece-… --clear`,
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if clear == (len(args) == 2) {
				return fmt.Errorf("name a machine, or pass --clear to remove the chat's pin")
			}
			chats, machines, conn, err := chatClients(cmd)
			if err != nil {
				return err
			}
			daemonID := ""
			if !clear {
				m, err := resolveRegistryMachine(cmd.Context(), machines, strings.TrimSpace(args[1]))
				if err != nil {
					return err
				}
				daemonID = m.GetDaemonId()
			}
			resp, err := chats.SetChatDaemon(cmd.Context(), connect.NewRequest(&reliantv1.SetChatDaemonRequest{
				ChatId:   strings.TrimSpace(args[0]),
				DaemonId: daemonID,
			}))
			if err != nil {
				return conn.Annotate(fmt.Errorf("setting the chat's machine: %w", err))
			}
			out := cmd.OutOrStdout()
			if clear {
				_, err = fmt.Fprintf(out, "Chat %s follows your default machine.\n", resp.Msg.GetChat().GetId())
				return err
			}
			_, err = fmt.Fprintf(out, "Chat %s runs on %s from its next turn.\n", resp.Msg.GetChat().GetId(),
				machineLabel(resp.Msg.GetChat().GetActiveDaemonId(), machineNames(cmd.Context(), machines)))
			return err
		},
	}
	cmd.Flags().BoolVar(&clear, "clear", false, "Remove the chat's machine pin, so it follows your default machine")
	return cmd
}

// machineNames maps machine ids to what Settings -> Machines calls them. A
// registry that cannot be read leaves the map empty: the chat commands then
// print ids, rather than fail over a label.
func machineNames(ctx context.Context, machines machineLister) map[string]string {
	names := map[string]string{}
	resp, err := machines.ListDaemons(ctx, connect.NewRequest(&reliantv1.ListDaemonsRequest{}))
	if err != nil {
		return names
	}
	for _, d := range resp.Msg.GetDaemons() {
		names[d.GetDaemonId()] = machineDisplayName(d)
	}
	return names
}

// machineLabel is a chat's machine for a person to read.
func machineLabel(daemonID string, names map[string]string) string {
	switch {
	case daemonID == "":
		return "(default machine)"
	case names[daemonID] != "":
		return fmt.Sprintf("%s (%s)", names[daemonID], daemonID)
	}
	return daemonID
}

// chatWorkspace is the branch workspace a chat runs in, or "main checkout".
func chatWorkspace(c *reliantv1.Chat) string {
	if c.GetWorktreeId() == "" {
		return "main checkout"
	}
	if b := c.GetWorktree().GetBranch(); b != "" {
		return b
	}
	return c.GetWorktreeId()
}

func chatStateName(s reliantv1.ChatState) string {
	if s == reliantv1.ChatState_CHAT_STATE_ARCHIVED {
		return "archived"
	}
	return "active"
}

func printChats(out io.Writer, chats []*reliantv1.Chat, names map[string]string) error {
	if len(chats) == 0 {
		_, err := fmt.Fprintln(out, "No chats.")
		return err
	}
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "ID\tTITLE\tMACHINE\tWORKSPACE\tSTATE\tLAST ACTIVE")
	for _, c := range chats {
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", c.GetId(), truncateTitle(c.GetTitle()), machineLabel(c.GetActiveDaemonId(), names),
			chatWorkspace(c), chatStateName(c.GetState()), c.GetLastActive())
	}
	return w.Flush()
}

func printChat(out io.Writer, c *reliantv1.Chat, names map[string]string, prs []*reliantv1.ChatPullRequest) error {
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintf(w, "ID:\t%s\n", c.GetId())
	fmt.Fprintf(w, "Title:\t%s\n", c.GetTitle())
	fmt.Fprintf(w, "Project:\t%s\n", c.GetProjectId())
	fmt.Fprintf(w, "Workspace:\t%s\n", chatWorkspace(c))
	machine := machineLabel(c.GetActiveDaemonId(), names)
	if c.GetNoMachine() {
		machine = "none (a chat with no machine)"
	}
	fmt.Fprintf(w, "Machine:\t%s\n", machine)
	if wf := c.GetWorkflowName(); wf != "" {
		fmt.Fprintf(w, "Workflow:\t%s\n", wf)
	}
	fmt.Fprintf(w, "State:\t%s\n", chatStateName(c.GetState()))
	fmt.Fprintf(w, "Last active:\t%s\n", c.GetLastActive())
	for i, pr := range prs {
		label := ""
		if i == 0 {
			label = "Pull requests:"
		}
		fmt.Fprintf(w, "%s\t%s\n", label, pr.GetUrl())
	}
	return w.Flush()
}

// truncateTitle keeps a table row on one line.
func truncateTitle(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 48 {
		return string(r[:47]) + "…"
	}
	return s
}

var chatJSON = protojson.MarshalOptions{UseProtoNames: true, EmitUnpopulated: false}

func writeProtoJSON(out io.Writer, m proto.Message) error {
	b, err := chatJSON.Marshal(m)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(out, string(b))
	return err
}

// writeChatJSON prints a chat in the proto's JSON form, with the pull
// requests opened from it as pull_requests when it has any.
func writeChatJSON(out io.Writer, c *reliantv1.Chat, prs []*reliantv1.ChatPullRequest) error {
	b, err := chatJSON.Marshal(c)
	if err != nil {
		return err
	}
	if len(prs) == 0 {
		_, err = fmt.Fprintln(out, string(b))
		return err
	}
	fields := map[string]json.RawMessage{}
	if err := json.Unmarshal(b, &fields); err != nil {
		return err
	}
	items := make([]json.RawMessage, len(prs))
	for i, pr := range prs {
		if items[i], err = chatJSON.Marshal(pr); err != nil {
			return err
		}
	}
	if fields["pull_requests"], err = json.Marshal(items); err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(fields)
}

// writeChatsJSON prints {"chats": [...]}, each chat in the proto's JSON
// form.
func writeChatsJSON(out io.Writer, chats []*reliantv1.Chat) error {
	items := make([]json.RawMessage, 0, len(chats))
	for _, c := range chats {
		b, err := chatJSON.Marshal(c)
		if err != nil {
			return err
		}
		items = append(items, b)
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(map[string][]json.RawMessage{"chats": items})
}
