package indexer

import (
	"context"
	"errors"
	"fmt"

	"github.com/gkoos/eris/connectors/acquire"
	"github.com/gkoos/eris/connectors/github"
	"github.com/gkoos/eris/internal/extract"
)

// githubSource is what the indexer needs from a repository connector. The consumer side of
// the interface lives here, so the connector module stays free of Eris.
type githubSource interface {
	// Resolve returns the commit a branch points at.
	Resolve(ctx context.Context, repo string, branch string) (string, error)
	// Commit returns the commit a full SHA names, failing when it does not exist.
	Commit(ctx context.Context, repo string, sha string) (string, error)
	// Tree lists the files of one commit with their blob ids.
	Tree(ctx context.Context, repo string, commit string, opts github.TreeOptions) (acquire.Listing, error)
	// Open reads one blob, capped at maxSize when that is above zero.
	Open(ctx context.Context, repo string, blobSHA string, maxSize int64) (*github.Blob, error)
}

// GitHubLoad is what a github source needs besides its configuration.
type GitHubLoad struct {
	// Client reads the repository.
	Client githubSource
	// CommitSHA and HasFailures are the checkpoint the index committed for the source last
	// time. Known is false for a source the index holds no result for, such as one being
	// indexed for the first time or one that was removed and added again.
	CommitSHA   string
	HasFailures bool
	Known       bool
	// Current reports whether the store still holds the document at this blob, with its
	// chunks and its vectors, so an unchanged blob is not read again.
	Current func(documentID string, blobSHA string) bool
	// Rebuild marks a run that builds a replacement index, which reads every blob again.
	Rebuild bool
}

// githubItems opens the blobs a listing named, by item path.
type githubItems struct {
	ctx    context.Context
	client githubSource
	repo   string
	shas   map[string]string
}

func (g githubItems) Open(key string, maxSize int64) (itemHandle, int64, error) {
	sha, ok := g.shas[key]
	if !ok {
		return nil, 0, &acquire.ItemError{Key: key, Err: errors.New("no blob was listed for this item")}
	}
	blob, err := g.client.Open(g.ctx, g.repo, sha, maxSize)
	if err != nil {
		return nil, 0, err
	}

	return blob, blob.Size(), nil
}

// loadGitHub reads one github source at a single commit.
//
// The run is pinned to the commit the branch points at when it starts, or to the configured
// commit for a pinned source, so a branch that moves while the source is being read cannot
// mix two trees. A blob the index already holds completely at the same path and blob id is
// kept without being downloaded again, which is also how a partial extraction keeps the
// warning it already reported. A path the tree no longer lists, or no longer makes
// eligible, is simply absent from the corpus, so the caller removes it from the index. A
// blob that cannot be downloaded or extracted completely is counted as failed and is not
// kept either: a remote source removes what it held for the item and retries on the next
// run.
//
// A failure of the source itself, such as an unreachable repository or a tree that cannot be
// listed completely, is returned as an error, and the caller commits nothing.
func loadGitHub(ctx context.Context, source Source, chunkSize int, overlap int, opts LoadOptions) (Corpus, error) {
	if opts.GitHub == nil || opts.GitHub.Client == nil {
		return Corpus{}, fmt.Errorf("source %q has no repository client", source.ID)
	}
	load := opts.GitHub

	var commit string
	var err error
	if source.Commit != "" {
		commit, err = load.Client.Commit(ctx, source.Repository, source.Commit)
	} else {
		commit, err = load.Client.Resolve(ctx, source.Repository, source.Branch)
	}
	if err != nil {
		return Corpus{}, err
	}

	// The index already holds this commit and left no failure behind: every document stays as
	// it is, and the tree is not read. An initial sync, a re-added source and a rebuild never
	// take this path, because none of them has a valid index to keep.
	if !load.Rebuild && load.Known && load.CommitSHA == commit && !load.HasFailures {
		return Corpus{CommitSHA: commit, KeepAll: true}, nil
	}

	listing, err := load.Client.Tree(ctx, source.Repository, commit, github.TreeOptions{Match: matchSourceFile})
	if err != nil {
		return Corpus{}, err
	}

	chunkSize, overlap = normalizeChunking(chunkSize, overlap)
	items := githubItems{ctx: ctx, client: load.Client, repo: source.Repository, shas: make(map[string]string, len(listing.Items))}
	for _, item := range listing.Items {
		items.shas[item.Key] = item.BlobSHA
	}

	skips := skipCounts{}
	for reason, count := range listing.Skipped {
		skips[skipReasonOf(reason)] += count
	}

	docs := make([]DocumentInput, 0, len(listing.Items))
	var partial []PartialDocument
	failed := 0
	// A blob is never compared by modification time: a repository reports none, and the blob
	// id is what says whether its content moved. The caller has already decided which blobs
	// are current, so the time-based skip is switched off here.
	extractOptions := opts
	extractOptions.Unchanged = nil

	for _, item := range listing.Items {
		if err := ctx.Err(); err != nil {
			return Corpus{}, err
		}

		file := sourceFile{RelPath: item.Key, BlobSHA: item.BlobSHA}
		docID := source.ID + "/" + item.Key

		// The same path at the same blob id, complete in the index: nothing to read.
		if load.Current != nil && load.Current(docID, item.BlobSHA) {
			docs = append(docs, DocumentInput{
				ID: docID, ExternalID: item.Key, SourceID: source.ID, SourceType: source.Type,
				LocalPath: item.Key, Revision: item.BlobSHA, Unchanged: true,
			})
			continue
		}

		if extractor, extracted := extract.Lookup(extensionOf(file.RelPath)); extracted {
			doc, outcome, err := loadExtracted(ctx, items, source, file, extractor, chunkSize, overlap, extractOptions)
			if err != nil {
				return Corpus{}, err
			}
			switch {
			case outcome.reason != "":
				skips.add(outcome.reason)
				if isItemFailure(outcome.reason) {
					failed++
				}
				continue
			case outcome.partial != nil:
				partial = append(partial, *outcome.partial)
				doc.Partial = true
			}
			docs = append(docs, doc)
			continue
		}

		content, err := readItem(items, file.RelPath, maxFileSize)
		switch {
		case errors.Is(err, acquire.ErrTooLarge):
			// Over the size the caller allows is a file that is not eligible, not a failure.
			skips.add(extract.ReasonTooLarge)
			continue
		case acquire.IsSourceError(err):
			return Corpus{}, err
		case ctx.Err() != nil:
			return Corpus{}, ctx.Err()
		case err != nil:
			skips.add(extract.ReasonUnreadable)
			failed++
			continue
		}

		doc, reason := textDocument(source, file, content, chunkSize, overlap)
		if reason != "" {
			skips.add(reason)
			continue
		}
		docs = append(docs, doc)
	}

	return Corpus{
		Documents:   docs,
		CommitSHA:   commit,
		Checked:     len(listing.Items),
		Skipped:     skips.total(),
		SkipReasons: skips.byName(),
		Partial:     partial,
		Failed:      failed,
	}, nil
}
