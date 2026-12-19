pub mod events;
pub mod fleet;
pub mod providers;
pub mod update;
pub mod vetting;
pub mod workflows;

/// Renovate's CLI definition, without setting up providers or starting workflows.
pub fn application() -> almanac::Application {
    almanac::Application {
        name: "almanac-renovate",
        workflows: workflows::all,
        setup: providers::all,
        verbs: fleet::VERBS,
    }
}
