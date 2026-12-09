# Estimator-pro business intent (M2)

Source: Mom-n-Pop `skills/estimator-engine/SKILL.md` v1.0.0 —
deterministic tiered pricing for service jobs, config-driven.

Price one property from explicit operator inputs: address, property
type (residential/commercial by square-footage tiers, or apartment
by bedroom flat rate), region (standard/premium), and add-on codes.
Apply tier lookup, configured minimums, per-sf or flat add-ons, the
tier-based cigarette-extended flat fee, and the premium-apartment
surcharge. Produce DRAFT line items, subtotal, ±range, confidence,
assumptions, validity days, and a sequential EST-YYYY-NNNN number.
Unknown codes and invalid inputs are actionable errors; prices are
never invented. Sample rate values are illustrative placeholders.

Non-goals: CRM writes, QuickBooks, emails, batch lists, UI,
external providers of any kind.
