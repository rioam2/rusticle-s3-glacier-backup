const status = document.getElementById("status");
function show(kind, text) {
  status.className = kind;
  status.textContent = text;
  if (kind === "error") status.focus();
}
try {
  const health = await (await fetch("/api/health")).json();
  if (health.status === "ok") show("ok", `✓ Healthy, using rustic ${health.rustic}`);
  else show("error", `✕ Unhealthy: ${health.error}. No backups exist yet, so none are affected. Check the container log.`);
} catch {
  show("error", "✕ The service did not answer. No backups exist yet, so none are affected. Check that the container is running, then reload.");
}
