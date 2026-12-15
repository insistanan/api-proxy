export function moveFocus(event: KeyboardEvent, selector: string, horizontal = false) {
  if (event.defaultPrevented || event.isComposing || !(event.currentTarget instanceof HTMLElement)) return
  const [prev, next] = horizontal ? ['ArrowLeft', 'ArrowRight'] : ['ArrowUp', 'ArrowDown']
  if (![prev, next, 'Home', 'End'].includes(event.key)) return
  const items = Array.from(event.currentTarget.querySelectorAll<HTMLElement>(selector)).filter(
    item => !item.matches(':disabled,[aria-disabled=true]')
  )
  const index = items.indexOf(event.target as HTMLElement)
  if (index < 0) return
  event.preventDefault()
  const target =
    items[
      event.key === 'Home'
        ? 0
        : event.key === 'End'
          ? items.length - 1
          : (index + (event.key === next ? 1 : -1) + items.length) % items.length
    ]
  target.focus()
  if (horizontal) target.click()
}
