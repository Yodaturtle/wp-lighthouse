import { mount } from 'svelte';
import './app.css';
import App from './App.svelte';
import { startBars } from './lib/bars.js';

mount(App, { target: document.getElementById('app') });
startBars();
