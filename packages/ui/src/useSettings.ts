import { inject, ref, shallowRef } from 'vue'
import { adminClient, errorText, type Settings } from './client'

export function useSettings<T>(section: string) {
  const api = inject(adminClient)!
  const current = shallowRef<Settings<T>>()
  const feedback = ref('')
  const busy = ref(false)
  const conflict = ref(false)
  const latest = shallowRef<T>()
  const path = '/admin/settings/' + section

  async function load() {
    busy.value = true
    try {
      current.value = await api.request<Settings<T>>(path)
      conflict.value = false
      feedback.value = ''
      return current.value.value
    } catch (error) {
      feedback.value = errorText(error)
    } finally {
      busy.value = false
    }
  }

  async function save(value: T) {
    if (!current.value || busy.value) return false
    busy.value = true
    feedback.value = ''
    try {
      const next = await api.request<Settings<T>>(path, 'PUT', { value, revision: current.value.revision })
      current.value = next
      feedback.value = '已保存'
      conflict.value = false
      latest.value = undefined
      return true
    } catch (error) {
      feedback.value = errorText(error)
      conflict.value = /409|conflict|冲突|已修改/i.test(feedback.value)
      if (conflict.value) feedback.value = '设置已在别处修改，请载入最新版本后核对草稿。'
      return false
    } finally {
      busy.value = false
    }
  }

  async function refreshRevision() {
    const saved = await load()
    if (saved) {
      latest.value = saved
      feedback.value = '已载入最新版本。当前草稿仍在，请核对后保存。'
    }
    return saved
  }

  return { current, feedback, busy, conflict, latest, load, save, refreshRevision }
}
