// Copyright (c) 2026 Reliant Labs

/**
 * The microphone, read on the browser's audio thread (an AudioWorklet module,
 * loaded by microphone.ts). It only gathers samples and posts them: while the
 * page is busy the messages wait, and nothing said is lost.
 */

/** What the audio thread's global scope has; TypeScript's DOM library does not declare it. */
declare const currentFrame: number;
declare const registerProcessor: (name: string, processor: unknown) => void;
declare const AudioWorkletProcessor: new () => { readonly port: MessagePort };

/** 64 ms at 16 kHz, as large as the frames of the ScriptProcessorNode. */
const FRAME = 1024;

/** One frame of the mic. */
export interface MicSamples {
  samples: Float32Array<ArrayBuffer>;
  /** What the clock (microphone.ts) read at its first sample. */
  clock: number;
  /** The context's sample count at its end. */
  end: number;
}

class MicProcessor extends AudioWorkletProcessor {
  private samples = new Float32Array(FRAME);
  private filled = 0;
  private clock = 0;

  /** The input's two channels are the mic and the clock. */
  process(inputs: Float32Array[][]): boolean {
    const [mic, clock] = inputs[0] ?? [];
    if (!clock?.[0]) return true; // not running yet
    for (let read = 0; read < mic.length; ) {
      if (this.filled === 0) this.clock = clock[read];
      const part = mic.subarray(read, read + FRAME - this.filled);
      this.samples.set(part, this.filled);
      this.filled += part.length;
      read += part.length;
      if (this.filled < FRAME) break;
      this.port.postMessage({ samples: this.samples, clock: this.clock, end: currentFrame + read } satisfies MicSamples, [this.samples.buffer]);
      this.samples = new Float32Array(FRAME);
      this.filled = 0;
    }
    return true;
  }
}

registerProcessor("reliant-mic", MicProcessor);
