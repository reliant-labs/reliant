import { registerStepComponents } from "../stepConfig";
import { ComputeStep } from "./ComputeStep";
import { ModelStep } from "./ModelStep";
import { CheckoutStep } from "./CheckoutStep";
import { BriefStep } from "./BriefStep";
import { ProjectChoiceStep } from "./ProjectChoiceStep";
import { GitHubConnectStep } from "./GitHubConnectStep";
import { FinishStep } from "./FinishStep";

registerStepComponents({
  'compute': ComputeStep,
  'model': ModelStep,
  'checkout': CheckoutStep,
  'brief': BriefStep,
  'project-choice': ProjectChoiceStep,
  'github-connect': GitHubConnectStep,
  'finish': FinishStep,
});
