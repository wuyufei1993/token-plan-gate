import { inject, nextTick, ref, type InjectionKey, type Ref } from 'vue'

export const requestScrollContainer: InjectionKey<Readonly<Ref<HTMLElement | null>>> = Symbol()

export function useRequestDetails(container = inject(requestScrollContainer, null)) {
  const selected = ref('')
  let trigger: HTMLButtonElement | undefined
  let scrollTop = 0

  async function openDetails(id: string, button: HTMLButtonElement) {
    const scroller = container?.value ?? document.scrollingElement
    trigger = button
    scrollTop = scroller?.scrollTop ?? 0
    selected.value = id
    await nextTick()
    if (selected.value === id) scroller?.scrollTo({ top: 0, behavior: 'instant' })
  }

  async function closeDetails() {
    selected.value = ''
    await nextTick()
    const scroller = container?.value ?? document.scrollingElement
    scroller?.scrollTo({ top: scrollTop, behavior: 'instant' })
    trigger?.focus({ preventScroll: true })
    trigger = undefined
  }

  return { selected, openDetails, closeDetails }
}
