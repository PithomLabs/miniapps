// Package auth binds Core's tenant records to the River adapter's
// TenantAuth interface (D-P4-02): the P3 store answers from the
// tenants table; unknown/inactive maps to river.ErrTenantUnknown
// (permanent — the job can never succeed).
package auth
