# 分支合并规范

- 功能分支合入 `main` 时，先在功能分支内将本次变更的提交 squash 为一个提交，再使用 `git merge --no-ff <branch>` 合并。
- 必须保留独立的 merge commit，即使可以 fast-forward 也使用 `--no-ff`。
- “squash 后 merge”指分支内压缩提交后再创建 merge commit；不要用 `git merge --squash` 在 `main` 上直接生成普通提交代替合并记录。
