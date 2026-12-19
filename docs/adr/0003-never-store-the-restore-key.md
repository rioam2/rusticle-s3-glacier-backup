# Never store the restore key

Rusticle stores only the backup key, which cannot read archived data or permanently delete anything. The more powerful restore key is pasted in for each restore and held in memory. If the container restarts during a restore, thawing carries on in AWS and is tracked with the backup key. Rusticle asks for the restore key again only when it must request or extend a thaw, or download.

This costs convenience on purpose: someone who takes over the container cannot read archived backups or run up retrieval charges unless a restore is in progress.
