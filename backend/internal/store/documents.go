// Document queries: create (deduplicated by SHA-256), get, list, delete,
// and linking documents to containers. The file bytes live in object
// storage; these rows hold only metadata and the S3 key.

package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"transitlog/backend/internal/domain"
)

// documentColumns and scanDocument are the single place the documents
// column order is written down. The last column gathers the linked
// containers, so every query returns a complete domain.Document.
const documentColumns = `d.id, d.original_filename, d.content_type, d.size_bytes,
	d.sha256, d.uploaded_at, d.s3_key,
	ARRAY(SELECT l.shipment_id FROM document_shipments l
	      WHERE l.document_id = d.id ORDER BY l.linked_at, l.shipment_id)`

// scanDocument reads one row selected with documentColumns.
func scanDocument(row pgx.Row) (domain.Document, error) {
	var d domain.Document
	err := row.Scan(&d.ID, &d.OriginalFilename, &d.ContentType, &d.SizeBytes,
		&d.SHA256, &d.UploadedAt, &d.S3Key, &d.ShipmentIDs)
	if d.ShipmentIDs == nil {
		d.ShipmentIDs = []uuid.UUID{}
	}
	return d, err
}

// NewDocument is what Create stores for a freshly uploaded file.
type NewDocument struct {
	ID               uuid.UUID
	SHA256           string
	S3Key            string
	OriginalFilename string
	ContentType      string
	SizeBytes        int64
}

// DocumentList is one page of documents, newest first.
type DocumentList struct {
	Items    []domain.Document `json:"items"`
	Total    int               `json:"total"`
	Page     int               `json:"page"`
	PageSize int               `json:"page_size"`
}

// Documents runs the queries on the documents and document_shipments
// tables.
type Documents struct {
	db *pgxpool.Pool
}

// NewDocuments returns a Documents that queries through db.
func NewDocuments(db *pgxpool.Pool) *Documents {
	return &Documents{db: db}
}

// Create inserts doc and links it to shipmentIDs, in one transaction. If a
// document with the same SHA256 already exists (including one inserted
// concurrently), nothing is inserted: the existing document gets the links
// instead, and created is false, so the caller knows its uploaded object
// is unused. An unknown shipment is ErrNotFound, and nothing changes.
func (s *Documents) Create(ctx context.Context, doc NewDocument, shipmentIDs []uuid.UUID) (d domain.Document, created bool, err error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return d, false, fmt.Errorf("begin: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after Commit

	id := doc.ID
	err = tx.QueryRow(ctx, `
		INSERT INTO documents (id, sha256, s3_key, original_filename, content_type, size_bytes)
		VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (sha256) DO NOTHING
		RETURNING id`,
		doc.ID, doc.SHA256, doc.S3Key, doc.OriginalFilename, doc.ContentType, doc.SizeBytes,
	).Scan(&id)
	created = true
	if errors.Is(err, pgx.ErrNoRows) {
		created = false
		if err := tx.QueryRow(ctx, `SELECT id FROM documents WHERE sha256 = $1`, doc.SHA256).Scan(&id); err != nil {
			return d, false, fmt.Errorf("find existing document: %w", err)
		}
	} else if err != nil {
		return d, false, translate(err)
	}

	if err := link(ctx, tx, id, shipmentIDs); err != nil {
		return d, false, err
	}
	if d, err = getDocument(ctx, tx, id); err != nil {
		return d, false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return d, false, fmt.Errorf("commit: %w", err)
	}
	return d, created, nil
}

// Get returns the document with the given id, or ErrDocumentNotFound.
func (s *Documents) Get(ctx context.Context, id uuid.UUID) (domain.Document, error) {
	return getDocument(ctx, s.db, id)
}

// getDocument is Get on any querier, so Create can read back inside its
// transaction.
func getDocument(ctx context.Context, q querier, id uuid.UUID) (domain.Document, error) {
	d, err := scanDocument(q.QueryRow(ctx,
		`SELECT `+documentColumns+` FROM documents d WHERE d.id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Document{}, ErrDocumentNotFound
	}
	if err != nil {
		return domain.Document{}, fmt.Errorf("get document: %w", err)
	}
	return d, nil
}

// GetBySHA256 returns the document whose file has the given hex digest, or
// ErrDocumentNotFound.
func (s *Documents) GetBySHA256(ctx context.Context, sum string) (domain.Document, error) {
	d, err := scanDocument(s.db.QueryRow(ctx,
		`SELECT `+documentColumns+` FROM documents d WHERE d.sha256 = $1`, sum))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Document{}, ErrDocumentNotFound
	}
	if err != nil {
		return domain.Document{}, fmt.Errorf("get document by hash: %w", err)
	}
	return d, nil
}

// List returns one page of every document, newest first. page is 1-based.
func (s *Documents) List(ctx context.Context, page, pageSize int) (DocumentList, error) {
	res := DocumentList{Page: page, PageSize: pageSize}
	if err := s.db.QueryRow(ctx, `SELECT count(*) FROM documents`).Scan(&res.Total); err != nil {
		return res, fmt.Errorf("count documents: %w", err)
	}
	items, err := collectDocuments(s.db.Query(ctx,
		`SELECT `+documentColumns+` FROM documents d
		 ORDER BY d.uploaded_at DESC, d.id
		 LIMIT $1 OFFSET $2`, pageSize, (page-1)*pageSize))
	if err != nil {
		return res, fmt.Errorf("list documents: %w", err)
	}
	res.Items = items
	return res, nil
}

// ListForShipment returns every document linked to shipment shipmentID,
// newest first, or ErrNotFound if the shipment doesn't exist.
func (s *Documents) ListForShipment(ctx context.Context, shipmentID uuid.UUID) ([]domain.Document, error) {
	var exists bool
	if err := s.db.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM shipments WHERE id = $1)`, shipmentID).Scan(&exists); err != nil {
		return nil, fmt.Errorf("check shipment: %w", err)
	}
	if !exists {
		return nil, ErrNotFound
	}
	docs, err := collectDocuments(s.db.Query(ctx,
		`SELECT `+documentColumns+` FROM documents d
		 JOIN document_shipments ds ON ds.document_id = d.id
		 WHERE ds.shipment_id = $1
		 ORDER BY d.uploaded_at DESC, d.id`, shipmentID))
	if err != nil {
		return nil, fmt.Errorf("list shipment documents: %w", err)
	}
	return docs, nil
}

// Link links document docID to each shipment in shipmentIDs. Links that
// already exist are left alone. An unknown document is
// ErrDocumentNotFound, an unknown shipment ErrNotFound; either way no link
// is added.
func (s *Documents) Link(ctx context.Context, docID uuid.UUID, shipmentIDs []uuid.UUID) error {
	return link(ctx, s.db, docID, shipmentIDs)
}

// link is Link on any querier. It is a single statement, so it is
// all-or-nothing even outside a transaction.
func link(ctx context.Context, q querier, docID uuid.UUID, shipmentIDs []uuid.UUID) error {
	if len(shipmentIDs) == 0 {
		return nil
	}
	_, err := q.Exec(ctx, `
		INSERT INTO document_shipments (document_id, shipment_id)
		SELECT $1, unnest($2::uuid[])
		ON CONFLICT DO NOTHING`, docID, shipmentIDs)
	if err != nil {
		return translate(err)
	}
	return nil
}

// Unlink removes the link between document docID and shipment shipmentID,
// or returns ErrLinkNotFound if there was none.
func (s *Documents) Unlink(ctx context.Context, docID, shipmentID uuid.UUID) error {
	cmd, err := s.db.Exec(ctx,
		`DELETE FROM document_shipments WHERE document_id = $1 AND shipment_id = $2`, docID, shipmentID)
	if err != nil {
		return fmt.Errorf("unlink document: %w", err)
	}
	if cmd.RowsAffected() == 0 {
		return ErrLinkNotFound
	}
	return nil
}

// Delete removes document id and its links, and returns its S3 key so the
// caller can delete the stored file. Unknown ids are ErrDocumentNotFound.
func (s *Documents) Delete(ctx context.Context, id uuid.UUID) (string, error) {
	var key string
	err := s.db.QueryRow(ctx, `DELETE FROM documents WHERE id = $1 RETURNING s3_key`, id).Scan(&key)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrDocumentNotFound
	}
	if err != nil {
		return "", fmt.Errorf("delete document: %w", err)
	}
	return key, nil
}

// collectDocuments scans every row of a documentColumns query, returning an
// empty (not nil) slice when there are none.
func collectDocuments(rows pgx.Rows, err error) ([]domain.Document, error) {
	if err != nil {
		return nil, err
	}
	docs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (domain.Document, error) {
		return scanDocument(r)
	})
	if err != nil {
		return nil, err
	}
	if docs == nil {
		docs = []domain.Document{}
	}
	return docs, nil
}
