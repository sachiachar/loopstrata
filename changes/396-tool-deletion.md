### Changed

- A deleted Tool now stays until no gateway has it, with the reason `Deleting` or `DeletionBlocked`. Then the copies of its document go, and the Tool. Install the new [controller-rights.yaml](policies/controller-rights.yaml) before the new controller. To delete a whole customer, delete its Tools too before its Org ([#396](https://github.com/sachiachar/loopstrata/issues/396)).
