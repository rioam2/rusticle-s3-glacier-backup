---
status: accepted
---

# One repository per storage class, chosen per plan

rustic combines pieces of many files into packs and shares duplicates across a repository, so a single file has no storage class of its own. Each plan therefore has one storage class, and Rusticle keeps one repository behind each class in use. All of them share a backup key, restore key and repository password, because one container holds the secrets anyway.

## Considered Options

- **Folder or pattern rules inside a plan.** Less setup, but each run would create several snapshots in different repositories.
- **File-size rules.** Size doesn't drive cost, because small files are packed together. Files crossing the limit would be uploaded again, and restoring one folder would span repositories.
- **Include S3 Standard for data that changes often.** In December 2026 it cost $0.023 per GB a month against $0.004 for Instant Retrieval, in both N. Virginia and Stockholm. Its advantage is having no 90-day minimum charge, but the default 90-day recovery window keeps deleted data billed that long anyway. Standard is cheaper to store only when data is billed for less than about 16 days in total. Instant Retrieval does charge $0.03 per GB restored.

## Consequences

Data is not deduplicated between classes. Changing a plan's class uploads everything again. The Standard decision is worth revisiting if the recovery window is ever allowed to be very short.
