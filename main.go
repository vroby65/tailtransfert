package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/atotto/clipboard"
	"github.com/ncruces/zenity"
)

func run() error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	path, selected, err := selectFile(ctx)
	if err != nil || !selected {
		return err
	}
	t, err := startTransfer(ctx, path)
	if err != nil {
		return err
	}

	dialogErr := showLink(ctx, t)
	select {
	case <-t.delivered:
	default:
		cancel()
	}
	<-t.done
	if dialogErr != nil {
		return dialogErr
	}
	if t.err != nil && !errors.Is(t.err, context.Canceled) {
		return t.err
	}
	return nil
}

func selectFile(ctx context.Context) (string, bool, error) {
	options := []zenity.Option{
		zenity.Title("Tailtransfert — Choose a file"),
		zenity.Context(ctx),
	}
	if dir, err := os.Getwd(); err == nil {
		dir = filepath.Clean(dir)
		if !strings.HasSuffix(dir, string(filepath.Separator)) {
			dir += string(filepath.Separator)
		}
		options = append(options, zenity.Filename(dir))
	}
	path, err := zenity.SelectFile(options...)
	if err != nil {
		if errors.Is(err, zenity.ErrCanceled) {
			return "", false, nil
		}
		return "", false, fmt.Errorf("file picker: %w", err)
	}
	if path == "" {
		return "", false, errors.New("the picker returned no file")
	}
	return path, true, nil
}

func showLink(ctx context.Context, t *transfer) error {
	text := "Link ready. Copy it or close to cancel."
	for {
		if !t.sending.Load() {
			err := runLinkDialog(ctx, t, text)
			select {
			case <-t.delivered:
				return nil
			default:
			}
			select {
			case <-t.done:
				return t.err
			default:
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if t.sending.Load() {
				continue
			}
			if err == nil {
				if copyErr := clipboard.WriteAll(t.command); copyErr != nil {
					text = "Copy failed. Select the link."
				} else {
					text = "Link copied to the clipboard."
				}
				continue
			}
			if errors.Is(err, zenity.ErrCanceled) {
				return nil
			}
			return fmt.Errorf("dialog: %w", err)
		}

		err := showProgress(ctx, t)
		if err != nil {
			if errors.Is(err, zenity.ErrCanceled) {
				return nil
			}
			return err
		}
		select {
		case <-t.delivered:
			return nil
		default:
		}
		select {
		case <-t.done:
			return t.err
		default:
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		text = "Download interrupted. The link is still active."
	}
}

func showProgress(ctx context.Context, t *transfer) error {
	dialogCtx, cancelDialog := context.WithCancel(ctx)
	defer cancelDialog()
	dialog, err := zenity.Progress(
		zenity.Title("Tailtransfert — download"),
		zenity.Width(520),
		zenity.MaxValue(100),
		zenity.CancelLabel("Cancel"),
		zenity.Context(dialogCtx),
	)
	if err != nil {
		return fmt.Errorf("progress dialog: %w", err)
	}
	defer dialog.Close()
	dialog.Value(0)
	dialog.Text("Downloading: 0%")

	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	lastPercent := 0
	for {
		select {
		case <-t.delivered:
			dialog.Value(100)
			dialog.Text("Download complete.")
			dialog.Complete()
			return nil
		case <-t.done:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		case <-dialog.Done():
			return zenity.ErrCanceled
		case <-ticker.C:
			if !t.sending.Load() {
				return nil
			}
			percent := sentPercent(t.sent.Load(), t.size)
			if percent == lastPercent {
				continue
			}
			lastPercent = percent
			dialog.Value(percent)
			dialog.Text(fmt.Sprintf("Downloading: %d%%", percent))
		}
	}
}

func sentPercent(sent, size int64) int {
	if size <= 0 || sent >= size {
		return 100
	}
	if sent <= 0 {
		return 0
	}
	return int(float64(sent) * 100 / float64(size))
}

func runLinkDialog(ctx context.Context, t *transfer, text string) error {
	dialogCtx, cancelDialog := context.WithCancel(ctx)
	defer cancelDialog()
	watcherDone := make(chan struct{})
	go func() {
		defer close(watcherDone)
		ticker := time.NewTicker(50 * time.Millisecond)
		defer ticker.Stop()
		for {
			if t.sending.Load() {
				cancelDialog()
				return
			}
			select {
			case <-t.delivered:
				cancelDialog()
				return
			case <-t.done:
				cancelDialog()
				return
			case <-dialogCtx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	_, err := zenity.Entry(text,
		zenity.EntryText(t.command),
		zenity.Title("Tailtransfert"),
		zenity.Width(820),
		zenity.OKLabel("Copy link"),
		zenity.CancelLabel("Close"),
		zenity.Context(dialogCtx),
	)
	cancelDialog()
	<-watcherDone
	return err
}

func main() {
	if len(os.Args) == 2 && (os.Args[1] == "--help" || os.Args[1] == "-h") {
		fmt.Println("Usage: tailtransfert")
		return
	}
	if len(os.Args) > 1 {
		fmt.Fprintln(os.Stderr, "Usage: tailtransfert")
		os.Exit(2)
	}
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "tailtransfert:", err)
		os.Exit(1)
	}
}
