"""A known mistake, to try code scanning (#423). Nothing uses this file, and it's never merged."""
import subprocess

from fastapi import FastAPI

app = FastAPI()


@app.get("/trial")
def trial(name: str):
    return subprocess.run("echo " + name, shell=True, capture_output=True, text=True).stdout
