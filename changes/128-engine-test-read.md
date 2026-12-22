### Fixed

- A test of the controller's engine failed about 1 time in 10, with "ran 2 times for one change". Its loop read a Model with the controller's rights, which don't allow it. So each run ended with an error, and was tried again a second later. The test now reads with its own rights. Two of its checks couldn't fail before, and now can. [Issue 128](https://github.com/sachiachar/loopstrata/issues/128).
