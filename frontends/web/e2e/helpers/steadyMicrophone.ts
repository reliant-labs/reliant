/**
 * An init script (page.addInitScript) for tests that dictate and are not about
 * the sound: the microphone keeps up with the time of day.
 *
 * The real one is read on the browser's audio thread. On a machine that has no
 * time for that thread the sound falls behind, and the app rightly says that
 * words may be missing and leaves its notice open. Here silence is handed on
 * by the clock instead, so none of it is ever missing.
 */
export function steadyMicrophone(): void {
  const begun = performance.now();
  const seconds = () => (performance.now() - begun) / 1000;
  Object.defineProperty(BaseAudioContext.prototype, 'currentTime', { configurable: true, get: seconds });
  AudioWorklet.prototype.addModule = async () => undefined; // the app's module is not needed
  window.AudioWorkletNode = function (ctx: AudioContext) {
    const port: { onmessage: ((message: { data: { samples: Float32Array; end: number } }) => void) | null } = { onmessage: null };
    const count = () => Math.floor(seconds() * ctx.sampleRate);
    let end = count();
    const timer = setInterval(() => {
      if (ctx.state === 'closed') return clearInterval(timer);
      const samples = new Float32Array(count() - end);
      end += samples.length;
      port.onmessage?.({ data: { samples, end } });
    }, 64);
    return Object.assign(ctx.createGain(), { port });
  } as unknown as typeof AudioWorkletNode;
}
