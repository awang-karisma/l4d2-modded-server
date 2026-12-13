import { onMount } from 'solid-js';
import GameSettings from './GameSettings';

export default function Setup(props) {
  onMount(() => { document.title = 'Game setup / Field Ledger'; });
  return <div class="frame"><header class="masthead"><span class="brand"><img src="/mark.svg" alt="" width="40" height="40" /><span><strong>Field Ledger</strong><small>Left 4 Dead 2 server</small></span></span></header><main class="setup-workspace"><h1>Set up your game server</h1><p>Review the effective settings before the first launch. Nothing is saved until the final step.</p><GameSettings setup active={() => true} api={props.api} onComplete={props.onComplete} onConcurrentComplete={props.onConcurrentComplete} /></main></div>;
}
