import { defineStore } from 'pinia'
import { shallowRef } from 'vue'
import { apiRequest } from '@/shared/services/http'
import type { JournalDay, JournalDetail, JournalStatus } from '@/types/usage-journal'

const fetchStatus = () => apiRequest<JournalStatus>('/usage-journal/status')
const fetchDay = (date: string) => apiRequest<JournalDetail>(`/usage-journal/days/${encodeURIComponent(date)}`)

export const useUsageJournal = defineStore('usage-journal', () => {
  const status = shallowRef<JournalStatus>()
  const days = shallowRef<JournalDay[]>([])
  const detail = shallowRef<JournalDetail>()
  let lifetime = 0
  let selection = 0

  const isCurrentSelection = (generation: number, revision: number) => generation === lifetime && revision === selection

  function clearCalendar() {
    days.value = []
    detail.value = undefined
  }

  async function loadStatus() {
    const generation = lifetime
    const snapshot = await fetchStatus()
    if (generation !== lifetime) return
    if (!status.value?.enabledAt || snapshot.enabledAt) status.value = snapshot
    return status.value
  }

  async function load(year?: number, date?: string) {
    const generation = lifetime
    const current = ++selection
    const snapshot = await fetchStatus()
    if (!isCurrentSelection(generation, current)) return
    if (!snapshot.enabledAt) {
      status.value = snapshot
      clearCalendar()
      return
    }
    const today = snapshot.today
    const activeYear = year ?? Number(today.slice(0, 4))
    const activeDate = date || (String(activeYear) === today.slice(0, 4) ? today : `${activeYear}-12-31`)
    const [calendar, ticket] = await Promise.all([
      apiRequest<JournalDay[]>(`/usage-journal/calendar?year=${activeYear}`),
      fetchDay(activeDate)
    ])
    if (!isCurrentSelection(generation, current)) return
    status.value = snapshot
    days.value = calendar
    detail.value = ticket
  }

  async function enable(timeZone: string) {
    const generation = lifetime
    const snapshot = await apiRequest<JournalStatus>('/usage-journal/enable', {
      method: 'POST',
      body: JSON.stringify({ timeZone })
    })
    if (generation !== lifetime) return
    status.value = snapshot
    await load()
  }

  async function select(date: string) {
    const generation = lifetime
    const current = ++selection
    const ticket = await fetchDay(date)
    if (isCurrentSelection(generation, current)) detail.value = ticket
  }

  function reset() {
    lifetime++
    selection++
    status.value = undefined
    clearCalendar()
  }

  return { status, days, detail, loadStatus, load, enable, select, reset }
})
