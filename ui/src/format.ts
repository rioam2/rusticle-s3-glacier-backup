export const when = (time: string | number) =>
  new Date(time).toLocaleString([], {
    weekday: 'short',
    day: 'numeric',
    month: 'short',
    hour: '2-digit',
    minute: '2-digit',
  })

/** In the units that AWS bills in: 1 GB is a billion bytes. */
export function size(bytes: number) {
  const units = ['B', 'KB', 'MB', 'GB', 'TB']
  let n = 0
  for (; bytes >= 999.5 && n < units.length - 1; n++) bytes /= 1000
  return `${bytes < 10 && n ? Math.round(bytes * 10) / 10 : Math.round(bytes)} ${units[n]}`
}

export function duration(seconds: number) {
  if (seconds < 60) return `${Math.max(0, Math.round(seconds))} s`
  const minutes = Math.round(seconds / 60)
  return minutes < 60 ? `${minutes} min` : `${Math.floor(minutes / 60)} h ${minutes % 60} min`
}

export const count = (n: number, one: string) => `${n.toLocaleString()} ${one}${n === 1 ? '' : 's'}`

/** The service's reasons are written without a capital and a full stop. */
export const sentence = (reason: string) => `${reason[0].toUpperCase()}${reason.slice(1)}.`

export function saveFile(content: Blob, name: string) {
  const link = document.createElement('a')
  link.href = URL.createObjectURL(content)
  link.download = name
  link.click()
  setTimeout(() => URL.revokeObjectURL(link.href), 60_000) // some browsers read it only after the click
}
