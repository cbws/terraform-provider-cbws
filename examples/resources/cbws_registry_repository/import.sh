# Repositories are imported by their resource name, which includes the region.
# A repository that held images before anything created it is imported the same way.
terraform import cbws_registry_repository.example projects/my-project/regions/nl-ein/repositories/releases
