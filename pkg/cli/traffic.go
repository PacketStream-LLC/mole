package cli

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/PacketStream-LLC/mole/internal/protocol"
	"github.com/spf13/cobra"
)

func newTrafficCmd() *cobra.Command {
	var (
		since    time.Duration
		until    string
		step     string
		by       []string
		tunnel   string
		consumer string
		server   string
		session  string
		srcIP    string
		dstIP    string
		leg      string
		kind     string
		asJSON   bool
	)
	cmd := &cobra.Command{
		Use:   "traffic",
		Short: "Show traffic for the tunnels you export and consume",
		Long: "Sum the bytes that crossed tunnels the caller can see: those its owner " +
			"exports, and sessions its owner consumed. An admin token sees every owner.\n\n" +
			"Relayed traffic is counted by the servers that carried it. A peer-to-peer " +
			"session crosses no server, so its traffic is what the exporting client told the " +
			"tower, unless that client runs with --disable-traffic-report. --type picks one " +
			"or the other; the default shows both together. --by rating tells relayed traffic " +
			"that counts towards a quota or bill (standard) from what an admin exempted (zero).\n\n" +
			"UP is consumer to exporter, DOWN exporter to consumer.",
		Args: cobra.NoArgs,
		Example: "  mole traffic --by tunnel\n" +
			"  mole traffic --tunnel web --since 168h --step 24h\n" +
			"  mole traffic --by session --since 1h\n" +
			"  mole traffic --by type,tunnel\n" +
			"  mole traffic --type relayed --by rating --since 720h\n" +
			"  mole traffic --by src_ip,tunnel --since 1h\n" +
			"  mole traffic --by deny_reason,src_ip",
	}
	resolve := clientFlags(cmd)
	cmd.Flags().DurationVar(&since, "since", 24*time.Hour, "how far back to look")
	cmd.Flags().StringVar(&until, "until", "", "end of the range, RFC 3339 (default now)")
	cmd.Flags().StringVar(&step, "step", "", "bucket the range in steps of this width, e.g. 1h; whole minutes")
	cmd.Flags().StringSliceVar(&by, "by", nil, "group by: tunnel, consumer, server, owner, session, leg, type, rating, src_ip, dst_ip, protocol, deny_reason (repeatable)")
	cmd.Flags().StringVar(&tunnel, "tunnel", "", "only this tunnel, by name or id")
	cmd.Flags().StringVar(&consumer, "consumer", "", "only sessions consumed by this client or server id")
	cmd.Flags().StringVar(&server, "server", "", "only traffic relayed by this server id")
	cmd.Flags().StringVar(&session, "session", "", "only this session id")
	cmd.Flags().StringVar(&srcIP, "src-ip", "", "only consumers connecting from this address")
	cmd.Flags().StringVar(&dstIP, "dst-ip", "", "only consumers reaching this server address")
	cmd.Flags().StringVar(&leg, "leg", "consumer",
		"client segment to count: \"consumer\" or \"exporter\" counts each session once; "+
			"\"all\" counts what every server carried, so a meshed session counts twice")
	cmd.Flags().StringVar(&kind, "type", "combined",
		"which traffic to count: \"relayed\" is what servers carried, \"p2p\" is what "+
			"exporting clients say they served peer to peer, \"combined\" is both")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the tower's answer as JSON")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		cfg, err := resolve()
		if err != nil {
			return err
		}
		ctx := cmd.Context()
		rest := tunnelREST(cmd, cfg)

		end := time.Now().UTC()
		if until != "" {
			if end, err = time.Parse(time.RFC3339, until); err != nil {
				return fmt.Errorf("--until: %w", err)
			}
		}
		params := url.Values{}
		params.Set("from", end.Add(-since).Format(time.RFC3339))
		params.Set("to", end.Format(time.RFC3339))
		params.Set("leg", leg)
		params.Set("type", kind)
		if step != "" {
			params.Set("step", step)
		}
		if len(by) > 0 {
			params.Set("group_by", strings.Join(by, ","))
		}
		if tunnel != "" {
			id, err := resolveTunnelRef(ctx, rest, cfg, "", tunnel)
			if err != nil {
				return err
			}
			params.Set("tunnel_id", id)
		}
		for key, v := range map[string]string{
			"consumer_id": consumer, "server_id": server, "session_id": session, "src_ip": srcIP, "dst_ip": dstIP,
		} {
			if v != "" {
				params.Set(key, v)
			}
		}

		resp, err := rest.QueryTraffic(ctx, params)
		if err != nil {
			return err
		}
		// A tower from before peer-to-peer was counted ignores the type and answers with
		// relayed traffic, which must not be shown as anything else.
		if resp.Type == "" && kind == "p2p" {
			return fmt.Errorf("this tower does not count peer-to-peer traffic")
		}
		if asJSON {
			return json.NewEncoder(cmd.OutOrStdout()).Encode(resp)
		}
		printTraffic(cmd, resp)
		return nil
	}
	return cmd
}

func printTraffic(cmd *cobra.Command, resp protocol.TrafficResponse) {
	out := cmd.OutOrStdout()
	if len(resp.Rows) == 0 {
		fmt.Fprintf(out, "no traffic between %s and %s\n", resp.From, resp.To)
		return
	}
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	var header []string
	if resp.Step != "" {
		header = append(header, "BUCKET")
	}
	for _, g := range resp.GroupBy {
		header = append(header, strings.ToUpper(g))
	}
	header = append(header, "UP", "DOWN", "TOTAL", "STREAMS", "DENIED")
	fmt.Fprintln(tw, strings.Join(header, "\t"))

	var up, down, streams, denied uint64
	for _, r := range resp.Rows {
		var cols []string
		if resp.Step != "" {
			cols = append(cols, r.Bucket)
		}
		for _, g := range resp.GroupBy {
			cols = append(cols, orDash(trafficDim(r, g)))
		}
		cols = append(cols, formatBytes(r.BytesUp), formatBytes(r.BytesDown),
			formatBytes(r.BytesUp+r.BytesDown), fmt.Sprint(r.StreamsOpened), fmt.Sprint(r.StreamsDenied))
		fmt.Fprintln(tw, strings.Join(cols, "\t"))
		up, down, streams, denied = up+r.BytesUp, down+r.BytesDown, streams+r.StreamsOpened, denied+r.StreamsDenied
	}
	if len(resp.Rows) > 1 {
		cols := make([]string, len(header)-5)
		if len(cols) > 0 {
			cols[0] = "total"
		}
		cols = append(cols, formatBytes(up), formatBytes(down), formatBytes(up+down), fmt.Sprint(streams), fmt.Sprint(denied))
		fmt.Fprintln(tw, strings.Join(cols, "\t"))
	}
	_ = tw.Flush()
}

func trafficDim(r protocol.TrafficRow, dim string) string {
	switch dim {
	case "tunnel":
		return r.TunnelID
	case "consumer":
		return r.ConsumerID
	case "server":
		return r.ServerID
	case "owner":
		return r.OwnerID
	case "session":
		return r.SessionID
	case "leg":
		return r.Leg
	case "type":
		return r.Type
	case "rating":
		return r.Rating
	case "src_ip":
		return r.SrcIP
	case "dst_ip":
		return r.DstIP
	case "protocol":
		return r.Protocol
	case "deny_reason":
		return r.DenyReason
	}
	return ""
}

// orDash shows an empty group value, traffic the tower could not attribute, as a dash.
func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func formatBytes(n uint64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := uint64(unit), 0
	for v := n / unit; v >= unit; v /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}
