package knowledge

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

// Which directory a document was synced from, and what it was made of then.
//
// The base itself cannot say either: a document id is a file's name, so a file
// deleted on disk looks the same as a note that never had one, and only a
// record of the source makes removing the first and sparing the second
// possible.
//
// A digest is written only when a document is completely in the base, and is
// blanked before anything about the document changes. An ingest that dies
// halfway therefore leaves a document that the next sync does again.

const sourcesTable = "steward_sources"

// SourceRecord is one synced document.
type SourceRecord struct {
	Source string // the name of the directory it came from
	Digest string // of its text and how it was read; empty means not finished
}

func (s *Store) hasSources(ctx context.Context) (bool, error) {
	var n int
	err := s.db.SQL().QueryRowContext(ctx,
		`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, sourcesTable).Scan(&n)
	return n > 0, err
}

// SourceRecords returns every synced document by id.
func (s *Store) SourceRecords(ctx context.Context) (map[string]SourceRecord, error) {
	out := map[string]SourceRecord{}
	if ok, err := s.hasSources(ctx); err != nil || !ok {
		return out, err
	}
	rows, err := s.db.SQL().QueryContext(ctx, `SELECT document_id, source, digest FROM `+sourcesTable)
	if err != nil {
		return nil, fmt.Errorf("read sources: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var r SourceRecord
		if err := rows.Scan(&id, &r.Source, &r.Digest); err != nil {
			return nil, err
		}
		out[id] = r
	}
	return out, rows.Err()
}

// RecordSource says where a document came from and what it was made of.
func (s *Store) RecordSource(ctx context.Context, docID string, r SourceRecord) error {
	if _, err := s.db.SQL().ExecContext(ctx, `CREATE TABLE IF NOT EXISTS `+sourcesTable+
		` (document_id TEXT PRIMARY KEY, source TEXT NOT NULL, digest TEXT NOT NULL)`); err != nil {
		return fmt.Errorf("record source of %s: %w", docID, err)
	}
	if _, err := s.db.SQL().ExecContext(ctx, `INSERT INTO `+sourcesTable+` (document_id, source, digest) VALUES (?, ?, ?)
		ON CONFLICT(document_id) DO UPDATE SET source = excluded.source, digest = excluded.digest`,
		docID, r.Source, r.Digest); err != nil {
		return fmt.Errorf("record source of %s: %w", docID, err)
	}
	return nil
}

// touchSource blanks a document's digest, because it is about to change.
func (s *Store) touchSource(ctx context.Context, docID string) error {
	if ok, err := s.hasSources(ctx); err != nil || !ok {
		return err
	}
	_, err := s.db.SQL().ExecContext(ctx, `UPDATE `+sourcesTable+` SET digest = '' WHERE document_id = ?`, docID)
	return err
}

// forgetSources drops the records of purged documents.
func (s *Store) forgetSources(ctx context.Context, docMatch string, prefix bool) error {
	if ok, err := s.hasSources(ctx); err != nil || !ok {
		return err
	}
	q, arg := `DELETE FROM `+sourcesTable+` WHERE document_id = ?`, docMatch
	if prefix {
		q, arg = `DELETE FROM `+sourcesTable+` WHERE document_id LIKE ?`, docMatch+"%"
	}
	_, err := s.db.SQL().ExecContext(ctx, q, arg)
	return err
}

// dropChunksFrom removes a document's chunks numbered keep and up: what a
// longer version of it left behind. Chunk ids are the document's id and a
// number, so a re-ingest overwrites the ones it has and never reaches these.
func (s *Store) dropChunksFrom(ctx context.Context, docID string, keep int) error {
	rows, err := s.db.SQL().QueryContext(ctx,
		`SELECT id FROM embeddings WHERE json_extract(metadata,'$.document_id') = ?`, docID)
	if err != nil {
		return fmt.Errorf("list chunks of %s: %w", docID, err)
	}
	defer rows.Close()
	var stale []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return err
		}
		num, ok := strings.CutPrefix(id, docID+"#")
		if !ok {
			continue
		}
		if n, err := strconv.Atoi(num); err == nil && n >= keep {
			stale = append(stale, id)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows.Close()
	if len(stale) == 0 {
		return nil
	}
	if err := s.db.Vector().DeleteBatch(ctx, stale); err != nil {
		return fmt.Errorf("delete old chunks of %s: %w", docID, err)
	}
	return nil
}

// hasDocumentGraph reports whether any entity in the graph came from docID.
func (s *Store) hasDocumentGraph(ctx context.Context, docID string) (bool, error) {
	var n int
	err := s.db.SQL().QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM graph_nodes, json_each(graph_nodes.properties, '$.source_document_ids') AS d
		WHERE graph_nodes.id LIKE 'entity:%' AND d.value = ?)`, docID).Scan(&n)
	return n > 0, err
}
