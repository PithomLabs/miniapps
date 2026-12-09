package store

import (
	"context"
	"time"
)

// KnowledgePack is a digest-pinned knowledge version. Immutable once
// any conversation references its digest (ErrImmutable).
type KnowledgePack struct {
	ID        string
	TenantID  string
	ProjectID string
	Version   string
	Digest    string
	BlobRef   string
	CreatedAt time.Time
	UpdatedAt time.Time
}

// PolicyBundle is a digest-pinned policy version (same rules).
type PolicyBundle struct {
	ID        string
	TenantID  string
	ProjectID string
	Version   string
	Digest    string
	BlobRef   string
	CreatedAt time.Time
	UpdatedAt time.Time
}

// CreateKnowledgePack pins one pack version to a same-tenant project.
func (s *Store) CreateKnowledgePack(ctx context.Context, tenantID, id, projectID, version, digest, blobRef string) (*KnowledgePack, error) {
	p := &KnowledgePack{ID: id, TenantID: tenantID, ProjectID: projectID,
		Version: version, Digest: digest, BlobRef: blobRef}
	now := nowUTC()
	err := s.db.QueryRow(ctx, `INSERT INTO knowledge_packs
		(id, tenant_id, project_id, version, digest, blob_ref, created_at, updated_at)
		SELECT $1, $2, $3, $4, $5, $6, $7, $7 WHERE EXISTS
		(SELECT 1 FROM projects WHERE id = $3 AND tenant_id = $2)
		RETURNING created_at, updated_at`,
		id, tenantID, projectID, version, digest, blobRef, now).Scan(
		&p.CreatedAt, &p.UpdatedAt)
	if err != nil {
		if isUnique(err) {
			return nil, ErrAlreadyExists
		}
		return nil, notFound(err)
	}
	return p, nil
}

// GetKnowledgePack reads one pack; cross-tenant is NotFound.
func (s *Store) GetKnowledgePack(ctx context.Context, tenantID, id string) (*KnowledgePack, error) {
	p := &KnowledgePack{}
	err := s.db.QueryRow(ctx, `SELECT id, tenant_id, project_id, version,
		digest, blob_ref, created_at, updated_at FROM knowledge_packs
		WHERE id = $1 AND tenant_id = $2`, id, tenantID).Scan(
		&p.ID, &p.TenantID, &p.ProjectID, &p.Version, &p.Digest,
		&p.BlobRef, &p.CreatedAt, &p.UpdatedAt)
	if err != nil {
		return nil, notFound(err)
	}
	return p, nil
}

// RepointKnowledgePack swaps a pack's blob_ref, but ONLY while no
// conversation references its digest. Referenced packs are immutable:
// publish a new version instead. The check and write are one
// statement (no TOCTOU).
func (s *Store) RepointKnowledgePack(ctx context.Context, tenantID, id, blobRef string) error {
	tag, err := s.db.Exec(ctx, `UPDATE knowledge_packs SET blob_ref = $1,
		updated_at = $2 WHERE id = $3 AND tenant_id = $4
		AND NOT EXISTS (SELECT 1 FROM conversations
			WHERE conversations.tenant_id = $4
			AND conversations.knowledge_digest = knowledge_packs.digest)`,
		blobRef, nowUTC(), id, tenantID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		// Distinguish "no such row" from "referenced": a second read
		// can only turn immutable->mutable if a conversation row is
		// deleted, which never happens (no deletes in P3).
		if _, gerr := s.GetKnowledgePack(ctx, tenantID, id); gerr != nil {
			return gerr
		}
		return ErrImmutable
	}
	return nil
}

// CreatePolicyBundle pins one bundle version to a same-tenant project.
func (s *Store) CreatePolicyBundle(ctx context.Context, tenantID, id, projectID, version, digest, blobRef string) (*PolicyBundle, error) {
	p := &PolicyBundle{ID: id, TenantID: tenantID, ProjectID: projectID,
		Version: version, Digest: digest, BlobRef: blobRef}
	now := nowUTC()
	err := s.db.QueryRow(ctx, `INSERT INTO policy_bundles
		(id, tenant_id, project_id, version, digest, blob_ref, created_at, updated_at)
		SELECT $1, $2, $3, $4, $5, $6, $7, $7 WHERE EXISTS
		(SELECT 1 FROM projects WHERE id = $3 AND tenant_id = $2)
		RETURNING created_at, updated_at`,
		id, tenantID, projectID, version, digest, blobRef, now).Scan(
		&p.CreatedAt, &p.UpdatedAt)
	if err != nil {
		if isUnique(err) {
			return nil, ErrAlreadyExists
		}
		return nil, notFound(err)
	}
	return p, nil
}

// RepointPolicyBundle is the policy-side twin of RepointKnowledgePack.
func (s *Store) RepointPolicyBundle(ctx context.Context, tenantID, id, blobRef string) error {
	tag, err := s.db.Exec(ctx, `UPDATE policy_bundles SET blob_ref = $1,
		updated_at = $2 WHERE id = $3 AND tenant_id = $4
		AND NOT EXISTS (SELECT 1 FROM conversations
			WHERE conversations.tenant_id = $4
			AND conversations.policy_digest = policy_bundles.digest)`,
		blobRef, nowUTC(), id, tenantID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		var one int
		gerr := s.db.QueryRow(ctx, `SELECT 1 FROM policy_bundles
			WHERE id = $1 AND tenant_id = $2`, id, tenantID).Scan(&one)
		if gerr != nil {
			return notFound(gerr)
		}
		return ErrImmutable
	}
	return nil
}

// GetKnowledgePackByDigest resolves a pack by content digest (P5
// resolver input); unknown digest is NotFound. Deliberately NOT
// tenant-scoped: digests are globally unique content addresses, so
// content is a pure function of the digest (same digest = same
// bytes for every tenant). Authorization lives in the run's pinned
// digests (the resolver only serves those), never in this lookup.
func (s *Store) GetKnowledgePackByDigest(ctx context.Context, digest string) (*KnowledgePack, error) {
	p := &KnowledgePack{}
	err := s.db.QueryRow(ctx, `SELECT id, tenant_id, project_id, version,
		digest, blob_ref, created_at, updated_at FROM knowledge_packs
		WHERE digest = $1`, digest).Scan(
		&p.ID, &p.TenantID, &p.ProjectID, &p.Version, &p.Digest,
		&p.BlobRef, &p.CreatedAt, &p.UpdatedAt)
	if err != nil {
		return nil, notFound(err)
	}
	return p, nil
}

// GetPolicyBundleByDigest resolves a bundle by content digest (P5
// resolver input); unknown digest is NotFound. Tenant-independent
// for the same content-addressing reason as packs.
func (s *Store) GetPolicyBundleByDigest(ctx context.Context, digest string) (*PolicyBundle, error) {
	p := &PolicyBundle{}
	err := s.db.QueryRow(ctx, `SELECT id, tenant_id, project_id, version,
		digest, blob_ref, created_at, updated_at FROM policy_bundles
		WHERE digest = $1`, digest).Scan(
		&p.ID, &p.TenantID, &p.ProjectID, &p.Version, &p.Digest,
		&p.BlobRef, &p.CreatedAt, &p.UpdatedAt)
	if err != nil {
		return nil, notFound(err)
	}
	return p, nil
}

// EnsureKnowledgePack inserts a pack row idempotently by digest
// (first writer wins; content-addressed identity makes concurrent
// creators converge). Used when pinning defaults.
func (s *Store) EnsureKnowledgePack(ctx context.Context, tenantID, id, projectID, version, digest, blobRef string) error {
	_, err := s.db.Exec(ctx, `INSERT INTO knowledge_packs
		(id, tenant_id, project_id, version, digest, blob_ref,
		 created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $7)
		ON CONFLICT (digest) DO NOTHING`,
		id, tenantID, projectID, version, digest, blobRef, nowUTC())
	return err
}

// EnsurePolicyBundle inserts a bundle row idempotently by digest.
func (s *Store) EnsurePolicyBundle(ctx context.Context, tenantID, id, projectID, version, digest, blobRef string) error {
	_, err := s.db.Exec(ctx, `INSERT INTO policy_bundles
		(id, tenant_id, project_id, version, digest, blob_ref,
		 created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $7)
		ON CONFLICT (digest) DO NOTHING`,
		id, tenantID, projectID, version, digest, blobRef, nowUTC())
	return err
}
