package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/heartleo/gemini-notebook-cli/notebook"
)

func (a *app) notebooksCommand() *cobra.Command {
	group := &cobra.Command{Use: "notebooks", Aliases: []string{"notebook"}, Short: "Create, read, list, and rename notebooks"}
	var title string
	create := &cobra.Command{Use: "create", Short: "Create a notebook", Args: exactArgs(0), RunE: func(cmd *cobra.Command, _ []string) error {
		client, err := a.client(cmd.Context())
		if err != nil {
			return err
		}
		out, err := client.CreateNotebook(cmd.Context(), title)
		return a.result(out, err)
	}}
	create.Flags().StringVar(&title, "title", "", "Notebook title (up to 500 characters)")
	get := &cobra.Command{Use: "get NOTEBOOK", Short: "Get notebook metadata", Args: exactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		client, err := a.client(cmd.Context())
		if err != nil {
			return err
		}
		out, err := client.GetNotebook(cmd.Context(), args[0])
		return a.result(out, err)
	}}
	var renamed string
	rename := &cobra.Command{Use: "rename NOTEBOOK", Short: "Change a notebook title", Args: exactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		client, err := a.client(cmd.Context())
		if err != nil {
			return err
		}
		out, err := client.RenameNotebook(cmd.Context(), args[0], renamed)
		return a.result(out, err)
	}}
	rename.Flags().StringVar(&renamed, "title", "", "New nonblank title")
	_ = rename.MarkFlagRequired("title")
	var listOptions notebook.ListOptions
	list := &cobra.Command{Use: "list", Short: "List notebooks", Args: exactArgs(0), RunE: func(cmd *cobra.Command, _ []string) error {
		client, err := a.client(cmd.Context())
		if err != nil {
			return err
		}
		out, err := client.ListNotebooks(cmd.Context(), listOptions)
		return a.result(out, err)
	}}
	listFlags(list, &listOptions)
	list.Flags().StringVar(&listOptions.Filter, "filter", "", "Ownership filter, e.g. notebook.is_owner = true")
	group.AddCommand(create, get, list, rename)
	return group
}

func listFlags(command *cobra.Command, options *notebook.ListOptions) {
	command.Flags().IntVar(&options.PageSize, "page-size", 50, "Results per page (1-100)")
	command.Flags().StringVar(&options.PageToken, "page-token", "", "Continue from a server page token")
	command.Flags().BoolVar(&options.All, "all", false, "Collect every page")
}

type waitOptions struct {
	wait     bool
	interval time.Duration
	timeout  time.Duration
}

func waitFlags(command *cobra.Command, options *waitOptions, standalone bool) {
	if !standalone {
		command.Flags().BoolVar(&options.wait, "wait", false, "Wait until the source becomes ACTIVE")
	}
	command.Flags().DurationVar(&options.interval, "poll-interval", 2*time.Second, "Processing poll interval (at least 1s)")
	command.Flags().DurationVar(&options.timeout, "wait-timeout", 10*time.Minute, "Maximum time to wait for processing")
}

func (o waitOptions) validate() error {
	if o.interval < time.Second || o.timeout <= 0 {
		return invalid("poll-interval must be at least 1s and wait-timeout must be positive")
	}
	return nil
}

func (a *app) finishSource(ctx context.Context, client *notebook.Client, source notebook.Source, options waitOptions) error {
	if a.options.dryRun {
		return nil
	}
	if !options.wait {
		return a.print(source)
	}
	if a.options.output == "json" {
		if err := writeJSONLine(a.runtime.Err, map[string]string{"event": "source_created", "name": source.Name}); err != nil {
			return err
		}
	} else {
		if _, err := fmt.Fprintf(a.runtime.Err, "Source created: %s; resume with sources wait %s\n", safeText(source.Name), safeText(source.Name)); err != nil {
			return err
		}
	}
	waitCtx, cancel := context.WithTimeout(ctx, options.timeout)
	defer cancel()
	out, err := client.WaitSource(waitCtx, source.Name, options.interval)
	return a.result(out, err)
}

func (a *app) parent(args []string) (string, error) {
	parent := a.options.notebook
	if len(args) > 0 {
		parent = args[0]
	}
	if parent == "" {
		return "", invalid("provide NOTEBOOK or set --notebook / config set notebook")
	}
	return notebook.NormalizeNotebook(parent)
}

func (a *app) sourceName(value string) (string, error) {
	if strings.HasPrefix(value, "notebooks/") {
		return value, nil
	}
	parent, err := a.parent(nil)
	if err != nil {
		return "", err
	}
	return parent + "/sources/" + value, nil
}

func (a *app) sourcesCommand() *cobra.Command {
	group := &cobra.Command{Use: "sources", Aliases: []string{"source"}, Short: "Ingest, upload, inspect, and wait for sources"}
	group.AddCommand(a.addSourceCommand(), a.uploadSourceCommand())
	get := &cobra.Command{Use: "get SOURCE", Short: "Get source metadata and processing state", Args: exactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		name, err := a.sourceName(args[0])
		if err != nil {
			return err
		}
		client, err := a.client(cmd.Context())
		if err != nil {
			return err
		}
		out, err := client.GetSource(cmd.Context(), name)
		return a.result(out, err)
	}}
	var listing notebook.ListOptions
	list := &cobra.Command{Use: "list [NOTEBOOK]", Short: "List sources", Args: rangeArgs(0, 1), RunE: func(cmd *cobra.Command, args []string) error {
		parent, err := a.parent(args)
		if err != nil {
			return err
		}
		client, err := a.client(cmd.Context())
		if err != nil {
			return err
		}
		out, err := client.ListSources(cmd.Context(), parent, listing)
		return a.result(out, err)
	}}
	listFlags(list, &listing)
	var options waitOptions
	wait := &cobra.Command{Use: "wait SOURCE", Short: "Poll an existing source until ACTIVE or a terminal failure", Args: exactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		if err := options.validate(); err != nil {
			return err
		}
		name, err := a.sourceName(args[0])
		if err != nil {
			return err
		}
		client, err := a.client(cmd.Context())
		if err != nil {
			return err
		}
		if a.options.dryRun {
			out, err := client.GetSource(cmd.Context(), name)
			return a.result(out, err)
		}
		ctx, cancel := context.WithTimeout(cmd.Context(), options.timeout)
		defer cancel()
		out, err := client.WaitSource(ctx, name, options.interval)
		return a.result(out, err)
	}}
	waitFlags(wait, &options, true)
	group.AddCommand(get, list, wait)
	return group
}

func (a *app) addSourceCommand() *cobra.Command {
	var title, sourceURL, text, textFile, mimeType string
	var markdown bool
	var options waitOptions
	command := &cobra.Command{Use: "add [NOTEBOOK]", Short: "Import a public HTTPS URL, inline text, or a text file", Args: rangeArgs(0, 1), RunE: func(cmd *cobra.Command, args []string) error {
		if err := options.validate(); err != nil {
			return err
		}
		parent, err := a.parent(args)
		if err != nil {
			return err
		}
		input := notebook.SourceInput{DisplayName: title, URL: sourceURL, MIMEType: mimeType}
		if cmd.Flags().Changed("text") {
			input.Text = new(text)
		}
		if cmd.Flags().Changed("text-file") {
			reader := a.runtime.In
			if textFile != "-" {
				file, err := os.Open(textFile)
				if err != nil {
					if errors.Is(err, fs.ErrNotExist) {
						return invalid("text file not found: " + textFile)
					}
					return fmt.Errorf("open text input: %w", err)
				}
				defer file.Close()
				if info, err := file.Stat(); err == nil && !info.Mode().IsRegular() {
					return invalid("--text-file must name a regular file, or - for standard input")
				}
				reader = file
			}
			data, err := io.ReadAll(io.LimitReader(reader, notebook.MaxInlineBytes+1))
			if err != nil {
				return fmt.Errorf("read text input: %w", err)
			}
			input.Text = new(string(data))
			if strings.EqualFold(filepath.Ext(textFile), ".md") && input.MIMEType == "" {
				input.MIMEType = "text/markdown"
			}
		}
		if markdown {
			input.MIMEType = "text/markdown"
		}
		client, err := a.client(cmd.Context())
		if err != nil {
			return err
		}
		source, err := client.CreateSource(cmd.Context(), parent, input)
		if err != nil {
			return err
		}
		return a.finishSource(cmd.Context(), client, source, options)
	}}
	command.Flags().StringVar(&title, "title", "", "Source display title")
	command.Flags().StringVar(&sourceURL, "url", "", "Public HTTPS webpage or captioned YouTube URL")
	command.Flags().StringVar(&text, "text", "", "Inline plain text")
	command.Flags().StringVar(&textFile, "text-file", "", "UTF-8 text/Markdown path, or - for stdin (max 1 MB)")
	command.Flags().StringVar(&mimeType, "mime-type", "", "Text MIME type: text/plain or text/markdown")
	command.Flags().BoolVar(&markdown, "markdown", false, "Treat text input as Markdown")
	command.MarkFlagsMutuallyExclusive("url", "text", "text-file")
	command.MarkFlagsOneRequired("url", "text", "text-file")
	waitFlags(command, &options, false)
	return command
}

func (a *app) uploadSourceCommand() *cobra.Command {
	var upload notebook.UploadOptions
	var options waitOptions
	command := &cobra.Command{Use: "upload [NOTEBOOK] FILE", Short: "Upload a supported file up to 200 MiB", Args: rangeArgs(1, 2), RunE: func(cmd *cobra.Command, args []string) error {
		if err := options.validate(); err != nil {
			return err
		}
		var parents []string
		if len(args) == 2 {
			parents = args[:1]
		}
		parent, err := a.parent(parents)
		if err != nil {
			return err
		}
		client, err := a.client(cmd.Context())
		if err != nil {
			return err
		}
		source, err := client.UploadSource(cmd.Context(), parent, args[len(args)-1], upload)
		if err != nil {
			return err
		}
		return a.finishSource(cmd.Context(), client, source, options)
	}}
	command.Flags().StringVar(&upload.DisplayName, "title", "", "Uploaded source display title")
	command.Flags().StringVar(&upload.MIMEType, "mime-type", "", "Override MIME type inferred from the file extension")
	command.Flags().BoolVar(&upload.Resumable, "resumable", false, "Use Google's two-request upload session protocol (no cross-process resume)")
	waitFlags(command, &options, false)
	return command
}
