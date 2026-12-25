### Changed

- The audience of a gateway's tokens comes from its provider in the Platform: its `audience`, or its name, and then `-models` or `-tools`. Before, it was always `loopstrata-models` or `loopstrata-tools`, and the setting had no effect. A Platform in which two providers get the same audience isn't `Ready`. [Issue 185](https://github.com/sachiachar/loopstrata/issues/185).
