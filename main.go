package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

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
}

func runLinkDialog(ctx context.Context, t *transfer, text string) error {
	dialogCtx, cancelDialog := context.WithCancel(ctx)
	defer cancelDialog()
	watcherDone := make(chan struct{})
	go func() {
		defer close(watcherDone)
		select {
		case <-t.delivered:
			cancelDialog()
		case <-t.done:
			cancelDialog()
		case <-dialogCtx.Done():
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
