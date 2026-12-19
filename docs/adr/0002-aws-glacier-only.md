# Support AWS Glacier storage classes only

General web UIs for rustic and restic already exist. Rusticle supports only repositories created by its own Terraform, in Glacier Instant Retrieval, Flexible Retrieval or Deep Archive. This lets it handle thawing, restore cost, locked data and tamper alerts properly. Support for other storage providers is deliberately declined, not missing.
