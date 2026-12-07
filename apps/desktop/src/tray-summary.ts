import { createApp } from 'vue'
import '@token-plan-gate/ui/style.css'
import { watchSystemTheme } from '@token-plan-gate/ui/theme'
import TraySummary from './TraySummary.vue'

document.addEventListener('contextmenu', event => event.preventDefault(), { capture: true })
watchSystemTheme()
createApp(TraySummary).mount('#app')
