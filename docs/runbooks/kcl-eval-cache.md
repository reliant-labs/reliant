# The KCL evaluation cache of a deploy

One `forge env deploy` needs the env's evaluated KCL dozens of times. Within one command forge can answer a repeat
from the first evaluation, when everything that evaluation read is unchanged. Nothing is kept after the command ends.

The end of `deploy.log` says what happened (the terminal does not):

    [deploy] KCL evaluations: 34 asked for, 34 run; 30 repeats compared, 0 differ

"not cacheable: 3 because …" names the reason an evaluation could not be shared, with the file.

## The switch

Set `FORGE_KCL_EVAL_CACHE` for the command. It applies to every evaluation of it.

| Value    | What happens                                                                                                               |
| -------- | -------------------------------------------------------------------------------------------------------------------------- |
| `off`    | Every evaluation runs. Use this if you suspect the cache.                                                                  |
| `verify` | Every evaluation runs. A repeat is compared with the first, and the fresh result is always the one used.                   |
| `on`     | A repeat is answered from the first evaluation.                                                                            |
| unset    | A project whose KCL reads no files, imports no other project and has no symlinks gets `on`. Every other one gets `verify`. |

## "two evaluations with the same inputs differ"

The deploy, or the dry run, went on with the fresh result, so nothing wrong was applied. It means forge missed
something the KCL reads:

1. Do not set `on` for that project.
2. Run `forge report-bug` with the line. It has the phase and both hashes, and no content.
