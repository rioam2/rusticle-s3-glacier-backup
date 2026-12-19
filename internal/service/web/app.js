const status = document.getElementById("status");
try {
  const health = await (await fetch("/api/health")).json();
  status.textContent = health.status === "ok"
    ? `✓ Healthy, using rustic ${health.rustic}`
    : `✕ Unhealthy: ${health.error}. No backups exist yet, so none are affected. Check the container log.`;
} catch {
  status.textContent = "✕ The service did not answer. No backups exist yet, so none are affected. Check that the container is running, then reload.";
}
