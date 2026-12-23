// Copyright (c) 2026 Reliant Labs

/**
 * The microphone, read on the browser's audio thread (an AudioWorklet module,
 * loaded by audio.ts). It only gathers samples and posts them: while the page
 * is busy the messages wait, and nothing said is lost.
 */

/** What the audio thread's global scope has; TypeScript's DOM library does not declare it. */
declare const currentFrame: number;
declare const registerProcessor: (name: string, processor: unknown) => void;
declare const AudioWorkletProcessor: new () => { readonly port: MessagePort };

/** 64 ms at 16 kHz, as large as the frames of the ScriptProcessorNode it replaces. */
const FRAME = 1024;

/** One frame of the mic: its samples, and the context's sample count at its end. */
export interface MicSamples {
  samples: Float32Array<ArrayBuffer>;
  end: number;
}

class MicProcessor extends AudioWorkletProcessor {
  private samples = new Float32Array(FRAME);
  private filled = 0;

  process(inputs: Float32Array[][]): boolean {
    const input = inputs[0]?.[0];
    if (!input) return true; // nothing is connected yet
    for (let read = 0; read < input.length; ) {
      const part = input.subarray(read, read + FRAME - this.filled);
      this.samples.set(part, this.filled);
      this.filled += part.length;
      read += part.length;
      if (this.filled < FRAME) break;
      this.port.postMessage({ samples: this.samples, end: currentFrame + read } satisfies MicSamples, [this.samples.buffer]);
      this.samples = new Float32Array(FRAME);
      this.filled = 0;
    }
    return true;
  }
}

registerProcessor("reliant-mic", MicProcessor);
