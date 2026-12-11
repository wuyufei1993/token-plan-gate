import { createApp } from 'vue'
import { adminClient } from '@token-plan-gate/ui/client'
import { watchSystemTheme } from '@token-plan-gate/ui/theme'
import '@token-plan-gate/ui/style.css'
import './base.css'
import './styles/requests.css'
import './styles/models.css'
import './styles/settings.css'
import { client } from './client'
import App from './App.vue'

watchSystemTheme()
createApp(App).provide(adminClient, client).mount('#app')
