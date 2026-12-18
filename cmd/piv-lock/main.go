package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/smartcard-go/clikit/cobrax"
	clikitcfg "github.com/smartcard-go/clikit/config"
	"github.com/smartcard-go/clikit/sheet"
	"github.com/smartcard-go/pcsc"
	"github.com/smartcard-go/piv-lock/internal/locker"
	"github.com/smartcard-go/piv-lock/internal/watcher"
	"github.com/spf13/cobra"
)

var (
	version = "dev"
	commit  = "none"
)

type app struct {
	configFile string
	configUsed string
	reader     string
	uuid       string
	grace      time.Duration
	anyCard    bool
	command    string
	notify     bool
	debug      bool
}

func (a *app) loadConfig(cmd *cobra.Command) error {
	v, used, err := clikitcfg.Load(cmd, clikitcfg.Options{
		AppName:       "piv-lock",
		EnvPrefix:     "PIV_LOCK",
		ConfigFile:    a.configFile,
		ForbiddenKeys: clikitcfg.DefaultForbiddenSecretKeys,
		Defaults: map[string]any{
			"grace": "2s",
		},
	})
	if err != nil {
		return err
	}
	a.configUsed = used
	a.reader = v.GetString("reader")
	if !cmd.Flags().Changed("reader") && os.Getenv("PIV_LOCK_READER") == "" {
		if r := os.Getenv("PIV_READER"); r != "" {
			a.reader = r
		}
	}
	a.uuid = v.GetString("uuid")
	a.grace = v.GetDuration("grace")
	a.anyCard = v.GetBool("any-card") || v.GetBool("any_card")
	a.command = v.GetString("command")
	a.notify = v.GetBool("notify")
	a.debug = v.GetBool("debug")
	return nil
}

func (a *app) logger() *slog.Logger {
	lvl := slog.LevelInfo
	if a.debug {
		lvl = slog.LevelDebug
	}
	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: lvl}))
}

func (a *app) runDaemon(ctx context.Context) error {
	lk, err := locker.Resolve(a.command)
	if err != nil {
		return err
	}
	log := a.logger()
	log.InfoContext(ctx, "starting piv-lock",
		"locker", lk.String(),
		"grace", a.grace,
		"reader", emptyOr(a.reader, "(all)"),
		"uuid", emptyOr(a.uuid, "(any)"),
		"any_card", a.anyCard,
	)

	events := make(chan watcher.Event, 16)
	go func() {
		defer close(events)
		for ev, err := range pcsc.Watch(ctx) {
			if err != nil {
				log.ErrorContext(ctx, "pcsc watch error", "err", err)
				return
			}
			select {
			case events <- watcher.Event{Reader: string(ev.Reader), Present: ev.Present()}:
			case <-ctx.Done():
				return
			}
		}
	}()

	var notifyFn watcher.NotifyFunc
	if a.notify {
		notifyFn = locker.Notify
	}
	w := watcher.New(watcher.Config{
		ReaderSelector: a.reader,
		CardUUID:       a.uuid,
		AnyCard:        a.anyCard,
		Grace:          a.grace,
		Notify:         notifyFn,
		Logger:         log,
	}, watcher.ProbePCSC, lk.Lock)

	return w.Run(ctx, events)
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	a := &app{}
	root := &cobra.Command{
		Use:   "piv-lock",
		Short: "Lock your desktop session when a PIV smartcard is removed",
		Long:  "Watch PC/SC smartcard readers and automatically lock the desktop session when the armed PIV card is removed (after an optional grace period).",
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
			if cmd.Name() == "version" || cmd.Name() == "completion" {
				return nil
			}
			return a.loadConfig(cmd)
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			return a.runDaemon(cmd.Context())
		},
	}
	root.SetOut(os.Stdout)
	root.SetErr(os.Stderr)

	pf := root.PersistentFlags()
	pf.StringVar(&a.configFile, "config", "", "path to config file (default: ~/.config/piv-lock/config.*)")
	pf.StringVarP(&a.reader, "reader", "r", "", "pin to one PC/SC reader (name or substring; env PIV_LOCK_READER, PIV_READER)")
	pf.StringVar(&a.uuid, "uuid", "", "pin to a specific CHUID Card UUID (env PIV_LOCK_UUID)")
	pf.DurationVar(&a.grace, "grace", 2*time.Second, "delay after removal before locking (env PIV_LOCK_GRACE)")
	pf.BoolVar(&a.anyCard, "any-card", false, "arm on any smartcard, not only PIV cards")
	pf.StringVar(&a.command, "command", "", "custom lock command (default: auto-detect loginctl/GNOME/xdg-screensaver)")
	pf.BoolVar(&a.notify, "notify", false, "show a desktop notification when the grace timer starts (Linux notify-send)")
	pf.BoolVarP(&a.debug, "debug", "d", false, "enable debug logging")

	root.AddCommand(
		&cobra.Command{
			Use:   "run",
			Short: "Run the watcher daemon in the foreground (default)",
			Args:  cobra.NoArgs,
			RunE:  func(cmd *cobra.Command, _ []string) error { return a.runDaemon(cmd.Context()) },
		},
		&cobra.Command{
			Use:   "test-lock",
			Short: "Immediately execute the configured lock command",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, _ []string) error {
				lk, err := locker.Resolve(a.command)
				if err != nil {
					return err
				}
				return lk.Lock(cmd.Context())
			},
		},
		&cobra.Command{
			Use:     "status",
			Aliases: []string{"readers"},
			Short:   "List PC/SC readers and detected PIV cards",
			Args:    cobra.NoArgs,
			RunE: func(cmd *cobra.Command, _ []string) error {
				rs, err := pcsc.ReadersContext(cmd.Context())
				if err != nil {
					return err
				}
				if len(rs) == 0 {
					_, err = fmt.Fprintln(cmd.OutOrStdout(), "No PC/SC readers found.")
					return err
				}
				s := sheet.New(cmd.OutOrStdout())
				s.Header("#", "READER", "PIV", "CARD UUID")
				for i, r := range rs {
					info := watcher.ProbePCSC(cmd.Context(), string(r))
					pivStr := "no"
					if info.IsPIV {
						pivStr = "yes"
					}
					s.Row(strconv.Itoa(i), string(r), pivStr, emptyOr(info.CardUUID, "-"))
				}
				return s.Flush()
			},
		},
		func() *cobra.Command {
			cfgCmd := &cobra.Command{Use: "config", Short: "Inspect resolved configuration"}
			cfgCmd.AddCommand(&cobra.Command{
				Use:   "show",
				Short: "Show resolved settings",
				Args:  cobra.NoArgs,
				RunE: func(cmd *cobra.Command, _ []string) error {
					lkStr := "(none found)"
					if lk, err := locker.Resolve(a.command); err == nil {
						lkStr = lk.String()
					}
					s := sheet.New(cmd.OutOrStdout())
					s.Row("Config file", emptyOr(a.configUsed, "(none)"))
					s.Row("Reader", emptyOr(a.reader, "(all)"))
					s.Row("Card UUID", emptyOr(a.uuid, "(any)"))
					s.Row("Grace", a.grace.String())
					s.Row("Any card", strconv.FormatBool(a.anyCard))
					s.Row("Notify", strconv.FormatBool(a.notify))
					s.Row("Lock command", lkStr)
					return s.Flush()
				},
			})
			return cfgCmd
		}(),
		&cobra.Command{
			Use:   "version",
			Short: "Print version information",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, _ []string) error {
				_, err := fmt.Fprintf(cmd.OutOrStdout(), "piv-lock %s (%s)\n", version, commit)
				return err
			},
		},
	)

	cobrax.ApplyNoFileCompletions(root)
	os.Exit(cobrax.MainContext(ctx, root, os.Args[1:]))
}

func emptyOr(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}
