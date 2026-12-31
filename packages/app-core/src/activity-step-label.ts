import { formatToolParams, type ToolInput } from './tool-formatters';
import { toolActionVerb, toolBaseName } from './tool-action';

/** The action-first label used by a turn's current tool on web and native. */
export function activityStepLabel(
  name: string,
  input: ToolInput | undefined,
  phase: 'live' | 'done',
  max = 48,
  inputSize?: number,
): string {
  return activityStepLabelFormatter(name, input, max, inputSize)(phase);
}

/** Compute the argument preview once when both phases are needed. */
export function activityStepLabelFormatter(name: string, input: ToolInput | undefined, max = 48, inputSize?: number) {
  const formatted = input === undefined ? undefined : formatToolParams(name, input, { inputSize });
  const preview = formatted?.summary?.trim();
  return (phase: 'live' | 'done'): string => {
    const verb = toolActionVerb(name, phase, input);
    const truncate = (text: string) => {
      const oneLine = text.replace(/\s+/g, ' ').trim();
      return oneLine.length > max ? `${oneLine.slice(0, max - 1)}…` : oneLine;
    };
    if (verb && preview && typeof formatted?.structured?.description === 'string') return truncate(preview);
    if (verb) return preview ? `${verb} ${truncate(preview)}` : verb;
    const base = toolBaseName(name);
    return preview ? `${base}(${truncate(preview)})` : base;
  };
}
