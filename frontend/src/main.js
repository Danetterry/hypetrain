import '@fontsource/inter/400.css';
import '@fontsource/inter/500.css';
import '@fontsource/inter/600.css';
import '@fontsource/inter/700.css';
import { mount } from 'svelte';
import './app.css';
import App from './App.svelte';
import { initializeUiFont } from './ui-fonts.js';

mount(App, { target: document.getElementById('app') });

void initializeUiFont();
