## components
- put it all in a dir `.work/`, gitignored like plan.md and plan.toml, should warn if not gitignored
- */.work/review.toml will replace just the review portion, and "work review {view|edit}" will replace "work edit ."
- metadata will go into */.work/meta.toml
- task.toml should mature into a checklist that covers development tasks, but also maybe somehow syncs with the issue? 

`meta.toml`
`task.toml`
`review.toml`

- .work
  - meta.toml
  - task.toml
  - meta.toml
  - {foo}.sh
  - {foo}.log

```sh
task = $1
dir = ./.work
script = ${dir}/${task}.sh
log = ${dir}/${task}.log
bat ${dir}/${task}.sh && ${dir}/${task}.sh |& tee -a ${task}.log || 
```
