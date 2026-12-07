import { createApp } from 'vue'
import { adminClient } from '@token-plan-gate/ui/client'
import '@token-plan-gate/ui/style.css'
import './desktop.css'
import { client } from './client'
import App from './App.vue'

const textInputTypes = ['text', 'search', 'email', 'url', 'tel', 'password', 'number']

document.addEventListener('contextmenu', event => {
  const target = event.target
  if (target instanceof HTMLTextAreaElement) return
  if (target instanceof HTMLInputElement && textInputTypes.includes(target.type)) return
  event.preventDefault()
}, { capture: true })

createApp(App).provide(adminClient, client).mount('#app')
