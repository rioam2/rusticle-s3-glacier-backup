import type { JSX } from 'preact'

const ring = <circle cx="12" cy="12" r="9" />

// The 24px line set from boards B2-Identity and DS-2 to DS-5.
const icons = {
  check: (
    <>
      {ring}
      <path d="M8 12.5l2.8 2.8 5.4-5.8" />
    </>
  ),
  warning: (
    <>
      <path d="M12 4.2l9 15.6H3z" />
      <path d="M12 10v4.2M12 17.2v.1" />
    </>
  ),
  clock: (
    <>
      {ring}
      <path d="M12 7v5.2l3.2 2" />
    </>
  ),
  cross: (
    <>
      {ring}
      <path d="M9 9l6 6M15 9l-6 6" />
    </>
  ),
  info: (
    <>
      {ring}
      <path d="M12 11v5M12 8v.1" />
    </>
  ),
  hourglass: (
    <>
      <path d="M7 4h10M7 20h10M8 4c0 5 8 5 8 8s-8 3-8 8" />
      <path d="M16 4c0 5-8 5-8 8" />
    </>
  ),
  play: (
    <>
      {ring}
      <path d="M10 8.5l5.5 3.5-5.5 3.5z" />
    </>
  ),
  pause: (
    <>
      {ring}
      <path d="M10 8.5v7M14 8.5v7" />
    </>
  ),
  slash: (
    <>
      {ring}
      <path d="M5.6 5.6l12.8 12.8" />
    </>
  ),
  bolt: <path d="M13 3L5 13.5h6L10 21l8-10.5h-6z" />,
  minus: (
    <>
      {ring}
      <path d="M8 12h8" />
    </>
  ),
  unknown: <circle cx="12" cy="12" r="9" stroke-dasharray="3 3.2" />,
  droplet: (
    <>
      <path d="M12 3c3 4 6 7 6 11a6 6 0 01-12 0c0-4 3-7 6-11z" />
      <path d="M9.5 14.5a2.5 2.5 0 002.5 2.5" />
    </>
  ),
  run: (
    <>
      <path d="M4 12a8 8 0 103-6.2" />
      <path d="M4 4.5V9h4.5" />
    </>
  ),
  download: <path d="M12 4v11M7.5 10.5L12 15l4.5-4.5M5 19.5h14" />,
  refresh: (
    <>
      <path d="M20 12a8 8 0 11-2.6-5.9" />
      <path d="M20 4v4.5h-4.5" />
    </>
  ),
  key: (
    <>
      <rect x="5" y="10.5" width="14" height="9.5" rx="2" />
      <path d="M8.5 10.5V8a3.5 3.5 0 017 0v2.5" />
    </>
  ),
  eye: (
    <>
      <path d="M2.5 12S6 5.5 12 5.5 21.5 12 21.5 12 18 18.5 12 18.5 2.5 12 2.5 12z" />
      <circle cx="12" cy="12" r="2.8" />
    </>
  ),
  bell: (
    <>
      <path d="M6 16.5V11a6 6 0 0112 0v5.5l1.5 1.5h-15z" />
      <path d="M10 20.5a2 2 0 004 0" />
    </>
  ),
  account: (
    <>
      <circle cx="12" cy="8" r="4" />
      <path d="M4.5 20a7.5 7.5 0 0115 0" />
    </>
  ),
  folder: <path d="M3.5 7.5a2 2 0 012-2h4l2 2.2h7a2 2 0 012 2v7.8a2 2 0 01-2 2h-13a2 2 0 01-2-2z" />,
  chevron: <path d="M9 6l6 6-6 6" />,
  list: <path d="M4 6h16M4 12h16M4 18h10" />,
  rocket: (
    <g transform="rotate(45 12 12)">
      <path d="M12 1.5c2.8 2.2 4 5.2 4 8.8l-1.3 4h-5.4L8 10.3c0-3.6 1.2-6.6 4-8.8z" />
      <circle cx="12" cy="8.5" r="1.5" />
      <path d="M8 11.5L5.8 15l2.6.3M16 11.5l2.2 3.5-2.6.3M10.5 17.5L12 21l1.5-3.5" />
    </g>
  ),
  sneaker: (
    <>
      <g transform="rotate(-8 14 13)">
        <path d="M8 18v-7.5c0-.6.4-1 1-1.1l3.5-.9 1.5 2.4c1.8.4 3.6 1.2 5.2 2.4.9.7 1.3 1.6 1.3 2.7V18z" />
        <path d="M8 18h11M11 12.8l1-1.5M13.5 13.5l.9-1.3" />
      </g>
      <path d="M1.5 11h3.5M1 14.5h4M2 18h3" />
    </>
  ),
  snowflake: (
    <>
      <path d="M12 2.5v19M3.8 7.25l16.4 9.5M20.2 7.25l-16.4 9.5" />
      <path d="M9.5 4.5L12 7l2.5-2.5M9.5 19.5L12 17l2.5 2.5M4.6 11.2l3.4-.9-.9-3.4M19.4 12.8l-3.4.9.9 3.4M7.1 17.1l.9-3.4-3.4-.9M16.9 6.9l-.9 3.4 3.4.9" />
    </>
  ),
} satisfies Record<string, JSX.Element>

export type IconName = keyof typeof icons

/** Icons are decoration: the words beside them carry the meaning. */
export function Icon({ name, size = 16, class: extra = '' }: { name: IconName; size?: number; class?: string }) {
  return (
    <svg
      class={`flex-none ${extra}`}
      width={size}
      height={size}
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      stroke-width={size < 16 ? 2 : 1.75}
      stroke-linecap="round"
      stroke-linejoin="round"
      aria-hidden="true"
    >
      {icons[name]}
    </svg>
  )
}

/** The mark. As the phone's menu button it turns into an X while the menu is open. */
export function Mark({ open = false, class: extra = '' }: { open?: boolean; class?: string }) {
  const bar = 'origin-center transition-panel [transform-box:fill-box]'
  return (
    <svg class={`flex-none fill-action ${extra}`} width="26" height="26" viewBox="0 0 28 28" aria-hidden="true">
      <rect
        class={`${bar} ${open ? 'translate-y-[8.75px] scale-y-50 rotate-45' : ''}`}
        x="3"
        y="3"
        width="22"
        height="4.5"
        rx="1.5"
      />
      <rect
        class={`${bar} ${open ? 'translate-y-[1.75px] scale-x-[1.467] scale-y-50 -rotate-45 opacity-100' : ''}`}
        x="6.5"
        y="10"
        width="15"
        height="4.5"
        rx="1.5"
        opacity=".7"
      />
      <rect class={`${bar} ${open ? 'opacity-0' : ''}`} x="10" y="17" width="8" height="4.5" rx="1.5" opacity=".45" />
      <rect class={`${bar} fill-brand ${open ? 'opacity-0' : ''}`} x="12.4" y="24" width="3.2" height="2.6" rx="1" />
    </svg>
  )
}

/** "rusticle" in Space Grotesk 600, as outlines so that the font isn't shipped. */
export function Wordmark() {
  return (
    <svg class="h-4 w-auto flex-none fill-text" viewBox="7 -71 349 73" role="img" aria-label="Rusticle">
      <path d="M18.8 0L7.3 0L7.3-49.4L18.6-49.4L18.6-43.7L20.3-43.7Q21.4-46.8 24-48.2Q26.6-49.6 30.2-49.6L36.2-49.6L36.2-39.4L30-39.4Q25-39.4 21.9-36.7Q18.8-34.1 18.8-28.6L18.8 0M64.3 0.8Q58.6 0.8 54.2-1.7Q49.8-4.3 47.4-9Q45-13.6 45-19.8L45-49.4L56.4-49.4L56.4-20.7Q56.4-14.7 59.4-11.8Q62.3-8.9 67.7-8.9Q73.8-8.9 77.3-12.9Q80.9-16.9 80.9-24.4L80.9-49.4L92.3-49.4L92.3 0L81.1 0L81.1-6.9L79.4-6.9Q78.1-4.2 74.7-1.7Q71.2 0.8 64.3 0.8M126.3 1.4Q116.7 1.4 110.5-2.8Q104.3-7 103-15.1L113.6-17.8Q114.3-14 116.1-11.8Q117.9-9.6 120.5-8.7Q123.2-7.8 126.3-7.8Q131-7.8 133.3-9.5Q135.7-11.2 135.7-13.8Q135.7-16.5 133.4-17.8Q131.2-19.1 126.6-20L123.5-20.5Q118.4-21.5 114.2-23.2Q110-25 107.4-28.1Q104.9-31.1 104.9-35.8Q104.9-43 110.3-46.9Q115.6-50.8 124.3-50.8Q132.6-50.8 138-47.1Q143.4-43.4 145-37.2L134.4-34Q133.6-38.2 130.9-40Q128.2-41.7 124.3-41.7Q120.3-41.7 118.1-40.3Q116-38.9 116-36.3Q116-33.7 118.2-32.4Q120.4-31.1 124.1-30.5L127.2-29.9Q132.7-28.9 137.2-27.3Q141.6-25.7 144.2-22.7Q146.8-19.7 146.8-14.6Q146.8-6.9 141.3-2.7Q135.7 1.4 126.3 1.4M188.9 0L175.2 0Q170.4 0 167.5-2.9Q164.7-5.7 164.7-10.6L164.7-39.9L151.8-39.9L151.8-49.4L164.7-49.4L164.7-65.3L176.2-65.3L176.2-49.4L190.4-49.4L190.4-39.9L176.2-39.9L176.2-12.5Q176.2-9.5 179-9.5L188.9-9.5L188.9 0M212.6 0L201.1 0L201.1-49.4L212.6-49.4L212.6 0M206.8-55.7Q203.7-55.7 201.5-57.7Q199.2-59.8 199.2-63.2Q199.2-66.6 201.5-68.7Q203.7-70.7 206.8-70.7Q210.1-70.7 212.3-68.7Q214.4-66.6 214.4-63.2Q214.4-59.8 212.3-57.7Q210.1-55.7 206.8-55.7M249.3 1.4Q242.1 1.4 236.3-1.6Q230.5-4.6 227.2-10.3Q223.8-16 223.8-24L223.8-25.4Q223.8-33.4 227.2-39.1Q230.5-44.8 236.3-47.8Q242.1-50.8 249.3-50.8Q256.4-50.8 261.4-48.3Q266.5-45.8 269.6-41.5Q272.7-37.1 273.6-31.7L262.5-29.4Q262.1-32.5 260.6-35.1Q259.1-37.6 256.4-39.1Q253.6-40.6 249.6-40.6Q245.5-40.6 242.3-38.9Q239-37.1 237.2-33.6Q235.3-30.1 235.3-25.2L235.3-24.2Q235.3-19.3 237.2-15.9Q239-12.4 242.3-10.6Q245.5-8.8 249.6-8.8Q255.7-8.8 258.9-12Q262-15.1 262.8-20.1L273.9-17.5Q272.7-12.3 269.6-8Q266.5-3.7 261.4-1.2Q256.4 1.4 249.3 1.4M295.6 0L284.1 0L284.1-70L295.6-70L295.6 0M331.8 1.4Q324.4 1.4 318.8-1.7Q313.1-4.9 310-10.7Q306.8-16.4 306.8-24.1L306.8-25.3Q306.8-33.1 309.9-38.8Q313-44.5 318.6-47.7Q324.2-50.8 331.5-50.8Q338.7-50.8 344.1-47.7Q349.5-44.5 352.5-38.8Q355.5-33.1 355.5-25.5L355.5-21.4L318.4-21.4Q318.6-15.6 322.5-12.1Q326.4-8.6 332.1-8.6Q337.7-8.6 340.4-11.1Q343.1-13.5 344.5-16.6L354-11.7Q352.6-9 350-6Q347.3-2.9 342.9-0.7Q338.5 1.4 331.8 1.4M318.5-30.1L343.8-30.1Q343.4-35 340.1-37.9Q336.7-40.8 331.4-40.8Q325.9-40.8 322.6-37.9Q319.3-35 318.5-30.1" />
    </svg>
  )
}
