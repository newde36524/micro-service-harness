"""Create a Go boundary for explicitly registered regression fixtures."""


def seed_template(repo):
    mod = repo / "go.mod"
    if not mod.exists():
        mod.write_text("module example.org/fixture\n")
