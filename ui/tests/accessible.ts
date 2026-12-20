import { AxeBuilder } from '@axe-core/playwright'
import { expect, type Page } from '@playwright/test'

/** Checks the page as it is now: axe, no sideways scrolling, and the size of touch targets. */
export async function expectAccessible(page: Page) {
  const { violations } = await new AxeBuilder({ page }).analyze()
  expect(violations.map((v) => `${v.id}: ${v.nodes.map((n) => `${n.target} ${n.failureSummary}`).join('\n')}`)).toEqual(
    [],
  )
  // Only a wide table may scroll sideways, inside its own box.
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(
    page.viewportSize()!.width,
  )
  const small = await page.locator('button, a[href], select, label:has(input)').evaluateAll((all) =>
    all
      .filter((e) => {
        const r = e.getBoundingClientRect()
        return r.width > 1 && r.height < 44 && !e.closest('tr')
      })
      .map((e) => e.outerHTML.slice(0, 120)),
  )
  expect(small, 'touch targets under 44px').toEqual([])
}
