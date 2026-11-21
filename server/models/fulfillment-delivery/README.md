# Fulfillment delivery recovery

This model follows one admitted target through acknowledgement, rollout parking, and completion. It asks who can take the next step after Fleet and its in-process addon restart together. The same fulfillment and generation remain outstanding throughout. [Model](delivery.qnt) · [Target delivery contract](../../../docs/design/architecture/target_delivery_contract.md#guarantees)

| Last committed report                    | Who owes the next action?                                                                                                                                                  |
| ---------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Pending                                  | Fleet can dispatch from the work item. An uncertain send leaves the current delivery eligible for another send, immediately or when its stored deadline expires.           |
| Retryable acknowledgement failure        | Fleet schedules the next attempt for the same rollout obligation. The retry deadline and the checkpoint selecting the next attempt commit together.                        |
| Accepted                                 | The addon finishes the accepted delivery. Fleet can park indefinitely. On startup the addon queries active deliveries and resumes the accepted one from its stored inputs. |
| Delivered or terminal completion failure | The report makes the rollout due. Fleet records the result and retires the work item.                                                                                      |

The committed report describes the current attempt. The model distinguishes an explicit retryable rejection before acceptance from a final failure after acceptance. An implementation using the same wire status for both needs enough durable context to make that decision after a restart. Transport return, acceptance, and completion are separate actions. The worker can arm a retry after sending, and the addon can report before or after that commit. [State and transitions](delivery.qnt) · [Scripted acknowledgement retry scenario](../../internal/addon/scripted/integration_test.go)

## What the checks establish

Safety requires the target's actual final result before retirement. For an accepted delivery, the addon must be applying it, be down, or still be starting up. Finishing startup while a parked delivery has no executor violates that property. Progress requires an admitted delivery eventually to retire with the expected result, assuming the pod eventually stays up and enabled operations and deadlines receive service. In particular, if the target fails acknowledgement twice and will then succeed, the rollout must reach success across every fair recovery schedule. TLC explores zero, one, or two retryable acknowledgement failures, either final outcome, and crashes between actions. It imposes no bound on the number of restarts before the pod stays up. [Checker instances and executable scenarios](delivery_checks.qnt)

Two controls change one rule at a time. Retiring on the first failed acknowledgement strands a rollout that could succeed on retry. Skipping recovery of accepted deliveries leaves a restarted addon listening for a dispatch that a parked rollout will never send. The scenarios also cover a retry deadline expiring during downtime and a final report committed before Fleet can consume it. [Recovery and failure traces](delivery_checks.qnt)

An acknowledgement in this model is a committed report. A crash before that commit leaves Fleet responsible for the pending delivery. Recovery after acceptance assumes the active record contains the inputs needed to resume. The model abstracts attempt identifiers, database fencing, generation changes and effects at the target. The scheduler model checks the Fleet transaction races. The target delivery POC explores generation ordering and effect fencing. [Scheduler model](../scheduler/README.md) · [Target delivery POC](../../../poc/fulfillment-delivery/README.md)

## Run the checks

From the repository root with Quint and Java available, run the scenarios, both controls, and the TLC safety and progress check together.

```sh
npx nx run server:test-fulfillment-delivery-model
```

To have TLC find each progress violation independently, run these commands in this model's directory. Each exits with a temporal counterexample.

```sh
quint verify delivery_checks.qnt --main=retire_on_ack_failure --backend=tlc --apalache-version=0.62.1 --temporal=progress --verbosity=3
quint verify delivery_checks.qnt --main=skip_accepted_on_startup --backend=tlc --apalache-version=0.62.1 --temporal=progress --verbosity=3
```
