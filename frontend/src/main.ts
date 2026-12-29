import { createApp } from 'vue'
import { createPinia } from 'pinia'
import { rootComponent } from './companion/bootstrap'
import './style.css'

createApp(rootComponent(location.search)).use(createPinia()).mount('#app')
